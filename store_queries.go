package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

type TaskStat struct {
	Task             string `json:"task"`
	Calls            int    `json:"calls"`
	Active           int    `json:"active"`
	OK               int    `json:"ok"`
	Failed           int    `json:"failed"`
	PromptTokens     int    `json:"prompt_tokens"`
	CompletionTokens int    `json:"completion_tokens"`
	SourceChars      int    `json:"source_chars"`
	ResultChars      int    `json:"result_chars"`
	AvgMS            *int   `json:"avg_ms"`
}

type StatsResponse struct {
	DBPath           string     `json:"db_path"`
	TotalCalls       int        `json:"total_calls"`
	ActiveCalls      int        `json:"active_calls"`
	OKCalls          int        `json:"ok_calls"`
	FailedCalls      int        `json:"failed_calls"`
	Retries          int        `json:"retries"`
	SuccessRate      *float64   `json:"success_rate"`
	PromptTokens     int        `json:"prompt_tokens"`
	CompletionTokens int        `json:"completion_tokens"`
	SourceChars      int        `json:"source_chars"`
	ResultChars      int        `json:"result_chars"`
	CompressionRatio *float64   `json:"compression_ratio"`
	EstSavedTokens   int        `json:"est_saved_tokens"`
	AvgOKMS          *int       `json:"avg_ok_ms"`
	Reviewed         int        `json:"reviewed"`
	Accepted         int        `json:"accepted"`
	ByTask           []TaskStat `json:"by_task"`
}

func (s *LogStore) GetStats() (*StatsResponse, error) {
	s.ReapStaleRunning(900)
	var total, active, okCalls, failed, retries, promptToks, compToks, srcChars, resChars, reviewed, accepted sql.NullInt64
	var avgOK sql.NullFloat64
	err := s.db.QueryRow(`
		SELECT
			COUNT(*),
			SUM(CASE WHEN status = 'running' THEN 1 ELSE 0 END),
			SUM(CASE WHEN status = 'ok' THEN 1 ELSE 0 END),
			SUM(CASE WHEN status NOT IN ('ok', 'running') THEN 1 ELSE 0 END),
			SUM(CASE WHEN retry_of IS NOT NULL THEN 1 ELSE 0 END),
			COALESCE(SUM(prompt_tokens), 0),
			COALESCE(SUM(completion_tokens), 0),
			COALESCE(SUM(source_chars), 0),
			COALESCE(SUM(result_chars), 0),
			AVG(CASE WHEN status = 'ok' THEN elapsed_ms END),
			SUM(CASE WHEN decision IS NOT NULL THEN 1 ELSE 0 END),
			SUM(CASE WHEN decision = 'accepted' THEN 1 ELSE 0 END)
		FROM calls
	`).Scan(&total, &active, &okCalls, &failed, &retries, &promptToks, &compToks, &srcChars, &resChars, &avgOK, &reviewed, &accepted)
	if err != nil {
		return nil, err
	}

	rows, err := s.db.Query(`
		SELECT
			task,
			COUNT(*),
			SUM(CASE WHEN status = 'running' THEN 1 ELSE 0 END),
			SUM(CASE WHEN status = 'ok' THEN 1 ELSE 0 END),
			SUM(CASE WHEN status NOT IN ('ok', 'running') THEN 1 ELSE 0 END),
			COALESCE(SUM(prompt_tokens), 0),
			COALESCE(SUM(completion_tokens), 0),
			COALESCE(SUM(source_chars), 0),
			COALESCE(SUM(result_chars), 0),
			AVG(CASE WHEN status = 'ok' THEN elapsed_ms END)
		FROM calls
		GROUP BY task
		ORDER BY COUNT(*) DESC, task ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byTask := []TaskStat{}
	for rows.Next() {
		var ts TaskStat
		var tActive, tOK, tFailed sql.NullInt64
		var tAvg sql.NullFloat64
		if err := rows.Scan(&ts.Task, &ts.Calls, &tActive, &tOK, &tFailed, &ts.PromptTokens, &ts.CompletionTokens, &ts.SourceChars, &ts.ResultChars, &tAvg); err == nil {
			ts.Active = int(tActive.Int64)
			ts.OK = int(tOK.Int64)
			ts.Failed = int(tFailed.Int64)
			if tAvg.Valid {
				v := int(math.Round(tAvg.Float64))
				ts.AvgMS = &v
			}
			byTask = append(byTask, ts)
		}
	}

	resp := &StatsResponse{
		DBPath:           s.Path,
		TotalCalls:       int(total.Int64),
		ActiveCalls:      int(active.Int64),
		OKCalls:          int(okCalls.Int64),
		FailedCalls:      int(failed.Int64),
		Retries:          int(retries.Int64),
		PromptTokens:     int(promptToks.Int64),
		CompletionTokens: int(compToks.Int64),
		SourceChars:      int(srcChars.Int64),
		ResultChars:      int(resChars.Int64),
		Reviewed:         int(reviewed.Int64),
		Accepted:         int(accepted.Int64),
		ByTask:           byTask,
	}
	completed := resp.OKCalls + resp.FailedCalls
	if completed > 0 {
		r := math.Round((float64(resp.OKCalls)/float64(completed))*1000) / 1000
		resp.SuccessRate = &r
	}
	if resp.ResultChars > 0 {
		c := math.Round((float64(resp.SourceChars)/float64(resp.ResultChars))*10) / 10
		resp.CompressionRatio = &c
	}
	if resp.PromptTokens > 0 {
		estRes := int(math.Round(float64(resp.ResultChars) / 4.0))
		if resp.PromptTokens > estRes {
			resp.EstSavedTokens = resp.PromptTokens - estRes
		}
	}
	if avgOK.Valid {
		v := int(math.Round(avgOK.Float64))
		resp.AvgOKMS = &v
	}
	return resp, nil
}

type CallRow struct {
	CallID           string   `json:"call_id"`
	PID              *int     `json:"pid"`
	Workspace        *string  `json:"workspace"`
	Task             string   `json:"task"`
	OutputFormat     *string  `json:"output_format"`
	RetryOf          *string  `json:"retry_of"`
	Status           string   `json:"status"`
	StartedAt        float64  `json:"started_at"`
	FinishedAt       *float64 `json:"finished_at"`
	ElapsedMS        *int     `json:"elapsed_ms"`
	PromptTokens     *int     `json:"prompt_tokens"`
	CompletionTokens *int     `json:"completion_tokens"`
	SourceChars      *int     `json:"source_chars"`
	ResultChars      *int     `json:"result_chars"`
	AnswerWords      *int     `json:"answer_words"`
	Sources          []string `json:"sources"`
	Instructions     *string  `json:"instructions"`
	ResponseText     *string  `json:"response_text,omitempty"`
	ResponsePreview  *string  `json:"response_preview,omitempty"`
	ErrorMessage     *string  `json:"error_message"`
	Decision         *string  `json:"decision"`
}

func scanCallRow(scanner interface{ Scan(...any) error }, full bool) (*CallRow, error) {
	var c CallRow
	var pid, elapsed, promptTok, compTok, srcChars, resChars, ansWords sql.NullInt64
	var ws, outFmt, retryOf, sourcesJSON, instr, respStr, errMsg, decision sql.NullString
	var finishedAt sql.NullFloat64
	if err := scanner.Scan(
		&c.CallID, &pid, &ws, &c.Task, &outFmt, &retryOf,
		&c.Status, &c.StartedAt, &finishedAt, &elapsed,
		&promptTok, &compTok, &srcChars, &resChars, &ansWords,
		&sourcesJSON, &instr, &respStr, &errMsg, &decision,
	); err != nil {
		return nil, err
	}
	if pid.Valid {
		v := int(pid.Int64)
		c.PID = &v
	}
	if ws.Valid {
		c.Workspace = &ws.String
	}
	if outFmt.Valid {
		c.OutputFormat = &outFmt.String
	}
	if retryOf.Valid {
		c.RetryOf = &retryOf.String
	}
	if finishedAt.Valid {
		c.FinishedAt = &finishedAt.Float64
	}
	if elapsed.Valid {
		v := int(elapsed.Int64)
		c.ElapsedMS = &v
	}
	if promptTok.Valid {
		v := int(promptTok.Int64)
		c.PromptTokens = &v
	}
	if compTok.Valid {
		v := int(compTok.Int64)
		c.CompletionTokens = &v
	}
	if srcChars.Valid {
		v := int(srcChars.Int64)
		c.SourceChars = &v
	}
	if resChars.Valid {
		v := int(resChars.Int64)
		c.ResultChars = &v
	}
	if ansWords.Valid {
		v := int(ansWords.Int64)
		c.AnswerWords = &v
	}
	c.Sources = []string{}
	if sourcesJSON.Valid && sourcesJSON.String != "" {
		_ = json.Unmarshal([]byte(sourcesJSON.String), &c.Sources)
	}
	if instr.Valid {
		c.Instructions = &instr.String
	}
	if respStr.Valid {
		if full {
			c.ResponseText = &respStr.String
		} else {
			c.ResponsePreview = &respStr.String
		}
	}
	if errMsg.Valid {
		c.ErrorMessage = &errMsg.String
	}
	if decision.Valid {
		c.Decision = &decision.String
	}
	return &c, nil
}

type CallsListResponse struct {
	Active []*CallRow `json:"active"`
	Calls  []*CallRow `json:"calls"`
}

func (s *LogStore) ListCalls(status, task string, limit int) (*CallsListResponse, error) {
	s.ReapStaleRunning(900)
	if limit < 1 {
		limit = 60
	}
	if limit > 500 {
		limit = 500
	}
	active := []*CallRow{}
	aRows, err := s.db.Query(`
		SELECT call_id, pid, workspace, task, output_format, retry_of,
		       status, started_at, finished_at, elapsed_ms,
		       prompt_tokens, completion_tokens, source_chars, result_chars, answer_words,
		       sources_json, instructions, response_text, error_message, decision
		FROM calls WHERE status = 'running' ORDER BY started_at DESC
	`)
	if err != nil {
		return nil, err
	}
	for aRows.Next() {
		if c, err := scanCallRow(aRows, true); err == nil {
			active = append(active, c)
		}
	}
	aRows.Close()

	var clauses []string
	var args []any
	switch status {
	case "failed":
		clauses = append(clauses, "status NOT IN ('ok', 'running')")
	case "ok", "running", "error", "timeout", "io_error", "abandoned":
		clauses = append(clauses, "status = ?")
		args = append(args, status)
	}
	if task != "" {
		clauses = append(clauses, "task = ?")
		args = append(args, task)
	}
	where := ""
	if len(clauses) > 0 {
		where = "WHERE " + strings.Join(clauses, " AND ")
	}
	args = append(args, limit)
	cRows, err := s.db.Query(fmt.Sprintf(`
		SELECT call_id, pid, workspace, task, output_format, retry_of,
		       status, started_at, finished_at, elapsed_ms,
		       prompt_tokens, completion_tokens, source_chars, result_chars, answer_words,
		       sources_json, instructions, substr(COALESCE(response_text, ''), 1, 400), error_message, decision
		FROM calls %s ORDER BY started_at DESC LIMIT ?
	`, where), args...)
	if err != nil {
		return nil, err
	}
	defer cRows.Close()

	calls := []*CallRow{}
	for cRows.Next() {
		if c, err := scanCallRow(cRows, false); err == nil {
			calls = append(calls, c)
		}
	}
	return &CallsListResponse{Active: active, Calls: calls}, nil
}

func (s *LogStore) GetCall(callID string) (*CallRow, error) {
	row := s.db.QueryRow(`
		SELECT call_id, pid, workspace, task, output_format, retry_of,
		       status, started_at, finished_at, elapsed_ms,
		       prompt_tokens, completion_tokens, source_chars, result_chars, answer_words,
		       sources_json, instructions, response_text, error_message, decision
		FROM calls WHERE call_id = ?
	`, callID)
	c, err := scanCallRow(row, true)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return c, err
}

func (s *LogStore) UsageJSON(callID, decision string) (string, error) {
	if (callID != "") != (decision != "") {
		return "", toolErr("Supply both call_id and decision to record a review.")
	}
	if callID != "" {
		if err := s.RecordDecision(callID, decision); err != nil {
			return "", err
		}
	}
	stats, err := s.GetStats()
	if err != nil {
		return "", err
	}
	byTask := map[string]any{}
	for _, t := range stats.ByTask {
		byTask[t.Task] = map[string]any{
			"calls":             t.Calls,
			"failed":            t.Failed,
			"prompt_tokens":     t.PromptTokens,
			"completion_tokens": t.CompletionTokens,
			"source_chars":      t.SourceChars,
			"result_chars":      t.ResultChars,
		}
	}
	var accRate any
	if stats.Reviewed > 0 {
		accRate = math.Round((float64(stats.Accepted)/float64(stats.Reviewed))*1000) / 1000
	}
	payload := map[string]any{
		"calls":             stats.TotalCalls,
		"failed":            stats.FailedCalls,
		"retries":           stats.Retries,
		"reviewed":          stats.Reviewed,
		"accepted":          stats.Accepted,
		"acceptance_rate":   accRate,
		"prompt_tokens":     stats.PromptTokens,
		"completion_tokens": stats.CompletionTokens,
		"source_chars":      stats.SourceChars,
		"result_chars":      stats.ResultChars,
		"by_task":           byTask,
	}
	b, err := json.Marshal(payload)
	return string(b), err
}
