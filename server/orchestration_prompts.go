package server

import (
	"github.com/Autumn-27/artex/agent"
	"log"
)

// reseedGoalsPrompt は goals ゴール分解器のプロンプトを【現在のコード既定】へ更新する。既定本文に
// 「先に操作制約(set_constraints)を抽出してからゴールを分解する」ステップが増えたが、SeedPromptIfEmpty は初回挿入のみで、
// 既存 DB の version 1 はこのステップを受け取れないため。ここではバージョン管理で【新しいバージョンを追加】して切り替える(ResetPromptToDefault)。
// 旧バージョンは履歴に残るので、ユーザーがカスタマイズしていた場合はバージョン履歴から復元できる。settings flag でガード → 1 回だけ。
// 以後また既定が変わったらこの flag を bump する。新規 DB では不要(SeedPromptIfEmpty が最新の既定を seed 済み)。
func (s *Server) reseedGoalsPrompt() {
	const flag = "goals_prompt_constraint_step_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // 成否にかかわらず 1 回だけ試行する
	a, err := s.m.pg.GetAgentByKey("goals")
	if err != nil || a == nil {
		return // 新規 DB で agent 行が未作成の場合、seedPrompts が最新の既定を直接 seed するためこのマイグレーションは不要
	}
	tmpl := agent.BuiltinPromptSeeds()["goals"]
	if tmpl == "" {
		return
	}
	// 新規 DB では seedPrompts が最新の既定を seed 済み → 現在のバージョンがすでにコード既定と等しいため、重複バージョンは追加しない。
	if cur, err := s.m.pg.CurrentPrompt(a.ID); err == nil && cur == tmpl {
		return
	}
	if _, err := s.m.pg.ResetPromptToDefault(a.ID, tmpl); err != nil {
		log.Printf("[prompts] goals プロンプトを新しい既定へ更新できませんでした: %v", err)
		return
	}
	log.Printf("[prompts] goals プロンプトに新しい既定バージョンを追加しました(操作制約の抽出ステップを追加、1 回のみ)")
}

// reseedMainAgentPrompt は mainagent プロンプトを【現在のコード既定】へ更新する。既定本文に「ゴールが全部
// 達成された後に add_intent で意図を直接投入するとき、人に正式なゴールとして登録するか問い返す」誘導が増えたが、SeedPromptIfEmpty は
// 初回挿入のみで、既存 DB のバージョンは受け取れない。バージョン管理で【新しいバージョンを追加】して切り替え(ResetPromptToDefault)、旧バージョンは
// 履歴に残るので、ユーザーがカスタマイズしていた場合はバージョン履歴から復元できる。settings flag でガード → 1 回だけ。新規 DB では不要
// (SeedPromptIfEmpty が最新の既定を seed 済み)。reseedGoalsPrompt と同じ構造。
func (s *Server) reseedMainAgentPrompt() {
	const flag = "mainagent_prompt_goalless_intent_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // 成否にかかわらず 1 回だけ試行する
	a, err := s.m.pg.GetAgentByKey("mainagent")
	if err != nil || a == nil {
		return // 新規 DB で agent 行が未作成の場合、seedPrompts が最新の既定を直接 seed するためこのマイグレーションは不要
	}
	tmpl := agent.BuiltinPromptSeeds()["mainagent"]
	if tmpl == "" {
		return
	}
	// 新規 DB では seedPrompts が最新の既定を seed 済み → 現在のバージョンがすでにコード既定と等しいため、重複バージョンは追加しない。
	if cur, err := s.m.pg.CurrentPrompt(a.ID); err == nil && cur == tmpl {
		return
	}
	if _, err := s.m.pg.ResetPromptToDefault(a.ID, tmpl); err != nil {
		log.Printf("[prompts] mainagent プロンプトを新しい既定へ更新できませんでした: %v", err)
		return
	}
	log.Printf("[prompts] mainagent プロンプトに新しい既定バージョンを追加しました(ゴール達成後の目標登録の問い返しを追加、1 回のみ)")
}

// reseedPlannerPrompt は planner プロンプトを【現在のコード既定】へ更新する。既定本文を簡潔に再構成し、「抑制」を
// 重複排除のみに格下げ、「深さをカバレッジより優先」「ハードルール：ゴール未達成で実行中の意図が無ければ必ず産出する」を追加、否定結論の再確認に上限を設けた。
// 既定に実質的な変更があるたびに下の flag(現在 v2)を bump し、既存 DB にもう一度適用する。SeedPromptIfEmpty は初回挿入のみで既存 DB のバージョンは受け取れないため、
// バージョン管理で【新しいバージョンを追加】して切り替え(ResetPromptToDefault)、旧バージョンは履歴に残るので、ユーザーがカスタマイズしていた場合はバージョン履歴から
// 復元できる。settings flag でガード → 1 回だけ。新規 DB では不要(SeedPromptIfEmpty が最新の既定を seed 済み)。
// reseedGoalsPrompt と同じ構造。
func (s *Server) reseedPlannerPrompt() {
	const flag = "planner_prompt_compact_realistic_v2"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // 成否にかかわらず 1 回だけ試行する
	a, err := s.m.pg.GetAgentByKey("planner")
	if err != nil || a == nil {
		return // 新規 DB で agent 行が未作成の場合、seedPrompts が最新の既定を直接 seed するためこのマイグレーションは不要
	}
	tmpl := agent.BuiltinPromptSeeds()["planner"]
	if tmpl == "" {
		return
	}
	// 新規 DB では seedPrompts が最新の既定を seed 済み → 現在のバージョンがすでにコード既定と等しいため、重複バージョンは追加しない。
	if cur, err := s.m.pg.CurrentPrompt(a.ID); err == nil && cur == tmpl {
		return
	}
	if _, err := s.m.pg.ResetPromptToDefault(a.ID, tmpl); err != nil {
		log.Printf("[prompts] planner プロンプトを新しい既定へ更新できませんでした: %v", err)
		return
	}
	log.Printf("[prompts] planner プロンプトに新しい既定バージョンを追加しました(簡潔化+抑制の重複排除化+深さ優先+否定再確認の上限、1 回のみ)")
}

// reseedWorkerPrompt は worker プロンプトを【現在のコード既定】へ更新する。既定本文の record_fact 段から「否定系の結論は
// 観察+試探的な読み方で書く」という一文を削り、confidence(observed/inferred)と「この意図の手段を出し切ったか」を切り離した(これらは planner を誤らせやすい)。
// あわせて facts 配列の分割を「互いに完全に独立で、統合できない」ごく少数の例外に絞り込んだ。flag を v3 に bump し、既存 DB にもう一度適用する。
// SeedPromptIfEmpty は初回挿入のみで既存 DB のバージョンは受け取れないため、バージョン管理で【新しいバージョンを追加】して切り替える。旧バージョンは履歴に残り復元できる。
// settings flag でガード → 1 回だけ。新規 DB では不要。reseedGoalsPrompt と同じ構造。
func (s *Server) reseedWorkerPrompt() {
	const flag = "worker_prompt_compact_v4"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // 成否にかかわらず 1 回だけ試行する
	a, err := s.m.pg.GetAgentByKey("worker")
	if err != nil || a == nil {
		return // 新規 DB で agent 行が未作成の場合、seedPrompts が最新の既定を直接 seed するためこのマイグレーションは不要
	}
	tmpl := agent.BuiltinPromptSeeds()["worker"]
	if tmpl == "" {
		return
	}
	// 新規 DB では seedPrompts が最新の既定を seed 済み → 現在のバージョンがすでにコード既定と等しいため、重複バージョンは追加しない。
	if cur, err := s.m.pg.CurrentPrompt(a.ID); err == nil && cur == tmpl {
		return
	}
	if _, err := s.m.pg.ResetPromptToDefault(a.ID, tmpl); err != nil {
		log.Printf("[prompts] worker プロンプトを新しい既定へ更新できませんでした: %v", err)
		return
	}
	log.Printf("[prompts] worker プロンプトに新しい既定バージョンを追加しました(コンテキスト参照段を list_assets/list_findings に絞り、list_facts/node_detail/asset_neighbors を削除、1 回のみ)")
}
