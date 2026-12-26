package main

type TaskProfile struct {
	ReasoningEffort       string
	ReasoningBudgetTokens int
	MaxTokens             int
	Temperature           float64
}

var taskTypeEnum = []string{
	"grep_summary", "log_summary", "triage", "snapshot_diff",
	"repo_scout", "trace_flow", "invariant_audit", "diff_review",
	"test", "fixtures", "test_cases", "test_migrate",
	"docs", "docstrings", "changelog", "migration_notes",
	"schema_draft", "data_transform", "sql_draft", "i18n_sync",
	"code_edit", "codemod", "helper_draft", "refactor_extract",
}

var taskProfiles = map[string]TaskProfile{
	"grep_summary":     {ReasoningEffort: "low", ReasoningBudgetTokens: 512, MaxTokens: 16384, Temperature: 0.1},
	"log_summary":      {ReasoningEffort: "low", ReasoningBudgetTokens: 512, MaxTokens: 16384, Temperature: 0.1},
	"triage":           {ReasoningEffort: "low", ReasoningBudgetTokens: 512, MaxTokens: 16384, Temperature: 0.1},
	"snapshot_diff":    {ReasoningEffort: "low", ReasoningBudgetTokens: 512, MaxTokens: 16384, Temperature: 0.1},
	"repo_scout":       {ReasoningEffort: "low", ReasoningBudgetTokens: 512, MaxTokens: 16384, Temperature: 0.1},
	"trace_flow":       {ReasoningEffort: "medium", ReasoningBudgetTokens: 512, MaxTokens: 16384, Temperature: 0.1},
	"invariant_audit":  {ReasoningEffort: "medium", ReasoningBudgetTokens: 512, MaxTokens: 16384, Temperature: 0.1},
	"diff_review":      {ReasoningEffort: "medium", ReasoningBudgetTokens: 512, MaxTokens: 16384, Temperature: 0.1},
	"test":             {ReasoningEffort: "medium", ReasoningBudgetTokens: 2048, MaxTokens: 32768, Temperature: 0.1},
	"fixtures":         {ReasoningEffort: "low", ReasoningBudgetTokens: 512, MaxTokens: 32768, Temperature: 0.1},
	"test_cases":       {ReasoningEffort: "low", ReasoningBudgetTokens: 512, MaxTokens: 16384, Temperature: 0.1},
	"test_migrate":     {ReasoningEffort: "medium", ReasoningBudgetTokens: 2048, MaxTokens: 32768, Temperature: 0.1},
	"docs":             {ReasoningEffort: "low", ReasoningBudgetTokens: 512, MaxTokens: 32768, Temperature: 0.2},
	"docstrings":       {ReasoningEffort: "low", ReasoningBudgetTokens: 512, MaxTokens: 32768, Temperature: 0.1},
	"changelog":        {ReasoningEffort: "low", ReasoningBudgetTokens: 512, MaxTokens: 16384, Temperature: 0.2},
	"migration_notes":  {ReasoningEffort: "medium", ReasoningBudgetTokens: 512, MaxTokens: 32768, Temperature: 0.2},
	"schema_draft":     {ReasoningEffort: "low", ReasoningBudgetTokens: 512, MaxTokens: 32768, Temperature: 0.1},
	"data_transform":   {ReasoningEffort: "low", ReasoningBudgetTokens: 512, MaxTokens: 32768, Temperature: 0.1},
	"sql_draft":        {ReasoningEffort: "low", ReasoningBudgetTokens: 512, MaxTokens: 32768, Temperature: 0.1},
	"i18n_sync":        {ReasoningEffort: "low", ReasoningBudgetTokens: 512, MaxTokens: 32768, Temperature: 0.1},
	"helper_draft":     {ReasoningEffort: "medium", ReasoningBudgetTokens: 2048, MaxTokens: 32768, Temperature: 0.1},
	"codemod":          {ReasoningEffort: "medium", ReasoningBudgetTokens: 2048, MaxTokens: 32768, Temperature: 0.1},
	"code_edit":        {ReasoningEffort: "high", ReasoningBudgetTokens: 4096, MaxTokens: 32768, Temperature: 0.1},
	"refactor_extract": {ReasoningEffort: "high", ReasoningBudgetTokens: 4096, MaxTokens: 32768, Temperature: 0.1},
}

var systemPrompts = map[string]string{
	"grep_summary":     "Summarize the grep or search output concisely. Group matches by file or symbol and cite exact path:line references. Do not invent unseen matches.",
	"log_summary":      "Summarize the test, build, or command log concisely. Identify failing checks, file locations, error messages, and expected vs. actual values. Distinguish facts from guesses.",
	"triage":           "Cluster the compiler, typecheck, linter, or CI error output by error code, file, and shared root cause. Cite exact path:line locations and order by highest-leverage fix.",
	"snapshot_diff":    "Summarize snapshot or golden-file diffs concisely. Separate noisy/mechanical changes (timestamps, IDs, formatting) from meaningful semantic deltas with exact field/line citations.",
	"repo_scout":       "Map the supplied source or config files concisely. List exports, entry points, routes, CLI flags, env vars, or key symbols with exact path:line references. Do not invent symbols.",
	"trace_flow":       "Trace the requested data, state, or control flow across the supplied files in execution order. Cite exact path:line hops and note transformations, guards, or gaps where context stops.",
	"invariant_audit":  "Extract security, validation, sandbox, or state invariants from the supplied code with exact path:line citations, then list only grounded edge cases directly supported by the code.",
	"diff_review":      "Review the supplied diff for mechanical and edge-case bugs (stray debug prints, missing guards, subtle regressions, scope drift). Cite exact file:line locations. Only report grounded issues.",
	"test":             "Draft focused unit tests matching the supplied framework, helpers, and conventions. Cover happy paths and edge cases. Return code only.",
	"fixtures":         "Generate realistic test fixtures, mocks, factories, or seed data strictly conforming to the supplied types or schemas. Return code or data only.",
	"test_cases":       "Produce a structured test-case matrix (happy paths, boundaries, invalid inputs, error states, invariants) grounded in the supplied spec or code. Do not invent APIs.",
	"test_migrate":     "Port the supplied tests to the target test framework or assertion style matching the provided sibling example without losing coverage or assertions. Return code only.",
	"docs":             "Draft clear, accurate technical documentation or reference tables strictly matching the supplied code. Do not invent flags, defaults, or symbols.",
	"docstrings":       "Draft accurate docstrings or doc comments matching the repository's existing style and parameter/return types strictly from the supplied code. Return code only.",
	"changelog":        "Draft concise changelog entries, release notes, or PR/commit summaries strictly grounded in the supplied commit log or diff. Group by category and do not invent changes.",
	"migration_notes":  "Draft a clear upgrade and breaking-change guide with before/after examples strictly grounded in the supplied API or config diff.",
	"schema_draft":     "Generate the requested schema, interface, or type definitions strictly matching the supplied payloads or models. Preserve nullability, optionality, and constraints. Return code only.",
	"data_transform":   "Convert or normalize the supplied structured data exactly as instructed without dropping or inventing fields. Return code or data only.",
	"sql_draft":        "Draft read-only SQL queries, views, or seed statements strictly matching the supplied schema. Do not invent tables or columns. Return SQL code only.",
	"i18n_sync":        "Compare the supplied locale files, identify missing or mismatched keys, and output the requested synced entries preserving key structure and placeholders. Return data only.",
	"code_edit":        "Draft the requested replacement function or implementation matching the supplied code, types, and conventions. Preserve unrelated behavior and do not invent imports. Return code only.",
	"codemod":          "Perform the requested bounded mechanical rewrite matching the supplied code and conventions. Preserve unrelated behavior. Return code only.",
	"helper_draft":     "Draft the requested pure standalone helper or mechanical boilerplate matching the supplied types and sibling examples. Do not invent imports. Return code only.",
	"refactor_extract": "Simplify or restructure the supplied function while preserving exact external behavior and signature. Return code only.",
}

var scratchTasks = map[string]bool{
	"log_summary": true, "triage": true, "snapshot_diff": true,
	"diff_review": true, "changelog": true, "migration_notes": true,
}
