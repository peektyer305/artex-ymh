package server

import (
	"encoding/json"
	"github.com/Autumn-27/artex/agent"
	"log"
)

// orchestrationToolSeeds seeds the cross-task tools into the tools table so they
// are bindable per-agent (default: bound to nobody — opt-in for orchestration
// agents). First-insert only, like the traffic seeds.
func (s *Server) seedOrchestrationTools() {
	// task-op + platform tools default-bind to the built-in Auto agent (元々プラットフォーム
	// 操作に使う)。SeedTool は初回挿入のみ有効で、既存 DB の seed 済み行は seedAutoDefaultBindings が補完バインドする。
	autoAgents, _ := json.Marshal([]string{"auto"})
	for _, t := range s.orchestrationTools() {
		schema, _ := json.Marshal(t.InputSchema())
		bindings := autoAgents
		if t.Name() == "bind_finding_traffic" {
			bindings = json.RawMessage(`["reporter"]`)
		}
		_ = s.m.PG().SeedTool(t.Name(), t.Description(), schema, bindings)
	}
	for _, t := range s.platformTools() {
		schema, _ := json.Marshal(t.InputSchema())
		_ = s.m.PG().SeedTool(t.Name(), t.Description(), schema, autoAgents)
	}
	s.refreshBuiltinToolSchemas()
	s.seedAutoDefaultBindings()
	s.seedPlannerDefaultBindings()
	s.seedPlannerListAssetsBinding()
	s.seedCompanyScopeRebind()
	s.seedWorkerReadToolsUnbind() // list_facts/node_detail/list_companies/クロス work 検索を worker からデフォルトでバインド解除(1 回のみ)
	s.seedAutoReportFindingBinding()
	s.unbindGoalMetDefault()
	s.reseedGoalsPrompt()             // goals プロンプトに「操作制約の抽出」ステップを追加 → 既存 DB に新デフォルトを 1 版追加(1 回のみ)
	s.reseedMainAgentPrompt()         // mainagent プロンプトに「ゴール達成後の add_intent で目標登録の要否を問い返す」を追加(1 回のみ)
	s.reseedPlannerPrompt()           // planner プロンプト：「意図 0 件」の正当理由の書き直し + 定量的な受け入れ確認を追加(1 回のみ)
	s.reseedWorkerPrompt()            // worker プロンプト：否定結論のエビデンス要件を追加(1 回のみ)
	s.seedReporterAgent()             // 「レポート作成」agent + ツールバインド + finding トリガーをプリセット(1 回のみ)
	s.upgradeReporterTriggerMessage() // 既存 DB の補完マイグレーション：reporter に evidence_version を返させる(1 回のみ)
	s.seedFindingTrafficTools()       // 任意のエビデンスパラメータと読み取り専用エビデンスツールを追加、ユーザー設定は維持
	s.seedFindingWorkflowTools()
	// 注：pentest のデフォルトツールバインドはマイグレーション不要。BuiltinToolSeeds が新規初期化時に
	// list_assets/insert_assets/report_finding/list_findings/list_companies を
	// pentest と一緒に seed 済み（旧 DB は無いため、マイグレーションは行わない）。
}

// refreshBuiltinToolSchemas propagates code schema/description changes on the
// orchestration + platform tools into already-seeded rows ONCE per version flag —
// SeedTool is first-insert-only, so a new param (e.g. spawn_task's llm_profile) never
// reaches an old DB otherwise. Preserves each tool's agent binding + enabled flag.
// Bump the flag whenever these tools' schemas/descriptions change in code.
func (s *Server) refreshBuiltinToolSchemas() {
	const flag = "tool_schema_refresh_v7_list_facts_paging"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	tools := append(s.orchestrationTools(), s.platformTools()...)
	for _, t := range tools {
		schema, _ := json.Marshal(t.InputSchema())
		if err := s.m.pg.RefreshToolDefaults(t.Name(), t.Description(), schema); err != nil {
			log.Printf("[tools] refresh %s schema failed: %v", t.Name(), err)
		}
	}
	// あわせて一部の組み込み agent ツールもコード既定へ更新する：
	//   - goal_met：既存 DB の seed 済み説明が「今ラウンドの計画を終了」という誤解を招く文言で、
	//     planner がこれを「空ラウンドを終わらせる」手段と受け取り、開始直後にタスク全体の完了と誤判定する。
	//   - insert_assets：related 入力(アセットが現在のタスクに関係するか、カバレッジに入れるかを示す)を追加したが、
	//     SeedTool は初回挿入のみのため、既存 DB の seed 済み schema はこの新パラメータを受け取れない。
	//   - list_facts：ページングに変更し limit/before/q 入力を追加したが、既存 DB の seed 済み空 schema では
	//     ツール管理ページに「パラメータなし」と表示され、モデルもこれらの説明を得られない。
	refreshBuiltin := map[string]bool{"goal_met": true, "insert_assets": true, "list_facts": true}
	for _, sd := range agent.BuiltinToolSeeds() {
		if !refreshBuiltin[sd.Key] {
			continue
		}
		schema, _ := json.Marshal(sd.Schema)
		if err := s.m.pg.RefreshToolDefaults(sd.Key, sd.Desc, schema); err != nil {
			log.Printf("[tools] refresh %s desc failed: %v", sd.Key, err)
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
	log.Printf("[tools] orchestration/platform ツールの schema をコード既定へ更新しました(1 回のみ)")
}

// unbindGoalMetDefault removes goal_met's default "planner" binding ONCE (guarded by
// a settings flag), so existing DBs match the new default of NO agent. goal_met bypasses
// per-goal prove_goal to declare the whole task done — powerful/risky and redundant with
// the prove_goal→auto-complete path — so it ships unbound; users can re-bind it per agent
// in the UI. A user's own binding to another agent is untouched (we only strip planner).
func (s *Server) unbindGoalMetDefault() {
	const flag = "goal_met_unbind_default_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.RemoveAgentFromTool("planner", "goal_met"); err != nil {
		log.Printf("[tools] goal_met を planner からバインド解除できませんでした: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedAutoReportFindingBinding adds "auto" to report_finding's binding ONCE so
// conversation-context agents can call it without requiring an intent_id.
func (s *Server) seedAutoReportFindingBinding() {
	const flag = "auto_report_finding_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.AddAgentToToolBinding("auto", []string{"report_finding"}); err != nil {
		log.Printf("[auto] report_finding のデフォルトバインドに失敗しました: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedPlannerDefaultBindings adds "planner" to report_finding's binding ONCE
// (guarded by a settings flag), so existing DBs — whose report_finding row was
// seeded as worker-only — also let the planner record findings. Fresh DBs already
// get it via PlannerTools(); this only backfills without overriding a user unbind.
func (s *Server) seedPlannerDefaultBindings() {
	const flag = "planner_report_finding_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.AddAgentToToolBinding("planner", []string{"report_finding"}); err != nil {
		log.Printf("[planner] report_finding のデフォルトバインドに失敗しました: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedPlannerListAssetsBinding adds "planner" to list_assets's binding ONCE
// (guarded by a settings flag), so existing DBs — whose list_assets row was seeded
// as auto/pentest-only — also let the planner query the asset store by DSL. Fresh
// DBs already get it via PlannerTools(); this only backfills without overriding a
// user unbind.
func (s *Server) seedPlannerListAssetsBinding() {
	const flag = "planner_list_assets_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.AddAgentToToolBinding("planner", []string{"list_assets"}); err != nil {
		log.Printf("[planner] list_assets のデフォルトバインドに失敗しました: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedCompanyScopeRebind changes add_company_scope's default binding ONCE on
// existing DBs (guarded by a settings flag): the tool moves off worker and onto
// planner — defining a company's asset scope is a planning/main/auto concern, not
// something a worker does mid-exploration. Fresh DBs already get planner via
// PlannerTools() and lack worker via WorkerTools(); this only backfills old rows.
// One-shot + flag-guarded so a user who later re-binds worker isn't overridden.
func (s *Server) seedCompanyScopeRebind() {
	const flag = "company_scope_rebind_v1" // worker→planner のデフォルトバインド切り替え
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.AddAgentToToolBinding("planner", []string{"add_company_scope"}); err != nil {
		log.Printf("[planner] add_company_scope のデフォルトバインドに失敗しました: %v", err)
		return
	}
	if err := s.m.pg.RemoveAgentFromTool("worker", "add_company_scope"); err != nil {
		log.Printf("[worker] add_company_scope のバインド解除に失敗しました: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedWorkerReadToolsUnbind strips the read-context / cross-work tools off worker's
// default binding ONCE on existing DBs (guarded by a settings flag): a worker executes
// one intent and writes back — reading facts/nodes/companies and pulling other workers'
// traces is a planning/main concern, not the executor's. Fresh DBs already lack these via
// WorkerTools(); this only backfills old rows without overriding a user who deliberately
// re-binds worker. Each RemoveAgentFromTool is per-tool + membership-guarded, so
// planner/mainagent bindings of the same tool are untouched.
func (s *Server) seedWorkerReadToolsUnbind() {
	const flag = "worker_readtools_unbind_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	for _, k := range []string{
		"list_facts", "node_detail", "list_companies",
		"search_all_worker_traces", "list_worker_traces", "get_worker_trace",
	} {
		if err := s.m.pg.RemoveAgentFromTool("worker", k); err != nil {
			log.Printf("[worker] %s を worker からバインド解除できませんでした: %v", k, err)
			return // エラー時は flag を立てず、次回起動時に再試行する
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedAutoDefaultBindings adds "auto" to the task-op + platform tools' bindings
// ONCE (guarded by a settings flag), so existing DBs whose tool rows were seeded
// before Auto existed still give Auto its default toolset — without re-adding it
// after a user deliberately unbinds.
func (s *Server) seedAutoDefaultBindings() {
	const flag = "auto_default_bindings_v3" // v3: 旧アセットツール名を置き換え、insert_assets/add_company_scope を追加
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	keys := make([]string, 0, len(platformToolKeys)+12)
	for _, t := range s.orchestrationTools() {
		keys = append(keys, t.Name())
	}
	keys = append(keys, platformToolKeys...)
	// アセットツール：Auto はプラットフォーム操作でアセットの確認/登録や企業スコープの管理をよく行う。
	keys = append(keys, "insert_assets", "add_company_scope", "list_assets")
	if err := s.m.pg.AddAgentToToolBinding("auto", keys); err != nil {
		log.Printf("[auto] デフォルトのバインド設定に失敗しました: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}
