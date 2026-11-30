package server

import (
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"log"
)

// reporterToolCallMessage は、必ず先に get_finding_traffic を 1 回読んでから報告を書くよう無条件に要求する。
// このツールは読み取り専用で「キャプチャのスイッチに依存しない」ため、自動バインドのオン/オフにかかわらず手動バインドされたエビデンスを読める。ここを
// 「自動バインドが有効なときだけ読む」と書くと、デフォルトが無効の設定では reporter が evidence_version を渡さず、
// SetFindingReportVersionByNodeID が legacy の意味論どおり -1 を書き込み、脆弱性の詳細と Markdown エクスポートが
// 以後ずっと「エビデンスが変更されました、レポートの更新待ち」のままになり、UI 上にそれを消せる入口が無くなる。
const reporterToolCallMessage = "直前に report_finding で脆弱性が 1 件登録されました。返された JSON の finding_id(独立した脆弱性レコード ID)と finding_node_id(探索ノード ID)を読み取ってください。" +
	"まず get_finding_traffic(finding_id) で現在の証拠一覧とその version を読み取ってください(空の一覧は正常です。そのままレポートを書いてください)。" +
	"実行ガイドで自動バインドが有効な場合は、読み取り前に今回の脆弱性のトラフィックを検証して関連付けてください。ノード詳細には finding_node_id を使用します。" +
	"最後に update_finding_report(finding_id=finding_node_id, report, evidence_version=実際に読み取った version) を呼び出して保存します。" +
	"evidence_version は必ず渡してください。渡さないとレポートは永続的に更新待ちとマークされます。2 種類の番号を混在させないでください。"

// 旧版のトリガーメッセージ(0.3.8 以前)。これと逐字一致するレコードだけが移行で上書きされ、ユーザーが変更したものはそのまま残る。
const reporterToolCallMessageV1 = "直前に report_finding で脆弱性が 1 件登録されました。トリガーのコンテキストから finding_id" +
	"(ツールが返す \"finding recorded: <id>\" の数字)とタスク id を取り出し、自分の役割に従ってその脆弱性の詳細なレポートを作成し、" +
	"最後に update_finding_report(finding_id, report) を呼び出して保存してください。"

// upgradeReporterTriggerMessage は、既存 DB でまだ既定文言のままの reporter トリガーメッセージを新バージョンへ更新する。
// seedReporterAgent は reporter_agent_seed_v1 でガードされ、agent 新規作成時にしかトリガーを書かないため、
// アップグレードしてきた DB は新しい文言を受け取れない。ツール schema は seedFindingTrafficTools が
// evidence_version を補ったが、reporter にそれを使わせるものは何も無い。1 回のみで、未変更の文言だけを上書きする。
func (s *Server) upgradeReporterTriggerMessage() {
	const flag = "reporter_trigger_evidence_version_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // 1 回だけ試行する
	triggers, err := s.m.pg.ListTriggersFor("reporter")
	if err != nil {
		log.Printf("[reporter] トリガーの読み込みに失敗しました: %v", err)
		return
	}
	for _, t := range triggers {
		if !t.OnToolCall || t.ToolCallMessage != reporterToolCallMessageV1 {
			continue // ユーザーが変更したか、または finding トリガーではない場合は触らない。
		}
		t.ToolCallMessage = reporterToolCallMessage
		if err := s.m.pg.UpdateTrigger(t); err != nil {
			log.Printf("[reporter] トリガーメッセージの更新に失敗しました: %v", err)
			return
		}
		log.Printf("[reporter] トリガーメッセージを evidence_version を読み取って返す版へ更新しました")
	}
}

// seedReporterAgent は「レポート作成」カスタム agent をプリセットする(builtin=false、UI で編集/削除可能)：
// update_finding_report + タスク照会ツールをバインドし、「report_finding が呼ばれたら起動」する
// トリガーを付ける。脆弱性が登録されるたびに起動して詳細レポートを書かせる。1 回のみ(settings flag でガード)：ユーザーが削除した後は再作成しない。
// 依存：orchestration ツールは本関数より上で SeedTool により登録済みのため、バインドできる。
func (s *Server) seedReporterAgent() {
	const flag = "reporter_agent_seed_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // 成否にかかわらず 1 回だけ試行する

	if exist, _ := s.m.pg.GetAgentByKey("reporter"); exist != nil {
		return // key は既に使用済み(ユーザーが手動作成した)。上書きしない
	}
	a, err := s.m.pg.CreateAgent("reporter", "レポート作成",
		"脆弱性の詳細レポート作成：脆弱性の発見時に自動で起動し、エビデンスと実行過程を取得して Markdown レポートを書いて書き戻す。")
	if err != nil {
		log.Printf("[reporter] agent の作成に失敗しました: %v", err)
		return
	}
	if err := s.m.pg.SeedPromptIfEmpty(a.ID, agent.ReporterDefaultPrompt); err != nil {
		log.Printf("[reporter] prompt の seed に失敗しました: %v", err)
	}
	// トリガーの実行戦略：parallel + none。1 脆弱性 1 レポート、複数の finding をそれぞれ並行して書く。
	// merge は必ず none：そうでないと(デフォルト all)finding の一斉発生が 1 回の実行にまとめられ、並行の意味がなくなる。
	// maxParallel=5：同時に最大 5 つのレポートセッションとし、瞬間的に LLM 呼び出しが増えすぎるのを避ける。
	if err := s.m.pg.SetAgentTriggerBehavior("reporter", "parallel", "none", 5); err != nil {
		log.Printf("[reporter] トリガーの実行戦略の設定に失敗しました: %v", err)
	}
	// 必要なツールをバインドする：レポートの書き込み + エビデンス/実行過程/状況の読み取り。
	if err := s.m.pg.AddAgentToToolBinding("reporter", []string{
		"update_finding_report", "get_task_node_detail", "list_task_findings",
		"get_task_worker_trace", "list_task_worker_traces", "search_task_worker_traces",
		"get_task_graph",
	}); err != nil {
		log.Printf("[reporter] ツールのバインドに失敗しました: %v", err)
	}
	// トリガー：report_finding が呼ばれると起動する（ツールは "finding recorded: <id>" を返して finding_id を渡し、
	// タスク id もトリガーメッセージに含まれる）。
	if _, err := s.m.pg.CreateTrigger(&db.AgentTrigger{
		AgentKey:        "reporter",
		Enabled:         true,
		OnToolCall:      true,
		ToolNames:       []string{"report_finding"},
		ToolCallMessage: reporterToolCallMessage,
	}); err != nil {
		log.Printf("[reporter] トリガーの作成に失敗しました: %v", err)
	}
	log.Printf("[reporter] 「レポート作成」agent + finding トリガーをプリセットしました")
}
