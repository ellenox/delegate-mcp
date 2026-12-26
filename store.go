package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const (
	maxInstructionsChars = 4096
	maxResponseChars     = 32768
	maxErrorChars        = 2048
)

const sqliteSchema = `
CREATE TABLE IF NOT EXISTS calls (
    call_id TEXT PRIMARY KEY,
    pid INTEGER,
    workspace TEXT,
    task TEXT NOT NULL,
    output_format TEXT,
    retry_of TEXT,
    status TEXT NOT NULL,
    started_at REAL NOT NULL,
    finished_at REAL,
    elapsed_ms INTEGER,
    prompt_tokens INTEGER,
    completion_tokens INTEGER,
    source_chars INTEGER,
    result_chars INTEGER,
    answer_words INTEGER,
    sources_json TEXT,
    instructions TEXT,
    response_text TEXT,
    error_message TEXT,
    decision TEXT
);
CREATE INDEX IF NOT EXISTS idx_calls_started_at ON calls(started_at DESC);
CREATE INDEX IF NOT EXISTS idx_calls_status ON calls(status);

CREATE TABLE IF NOT EXISTS leases (
    lease_id TEXT PRIMARY KEY,
    pid INTEGER NOT NULL,
    acquired_at REAL NOT NULL,
    expires_at REAL NOT NULL
);

CREATE TABLE IF NOT EXISTS kv (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
`

func clipString(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return s[:limit-16] + "\n...[truncated]"
}

func defaultDBPath() string {
	return filepath.Join(defaultBinaryDir(), "delegate_log.db")
}

func resolveDBPathFromConfig(cfg Config) string {
	raw := cfg.LogDB
	if raw == "" {
		if _, set := os.LookupEnv("DELEGATE_LOG_DB"); set {
			return ""
		}
		return defaultDBPath()
	}
	trimmed := strings.TrimSpace(strings.ToLower(raw))
	if trimmed == "0" || trimmed == "off" || trimmed == "false" || trimmed == "none" {
		return ""
	}
	if strings.HasPrefix(raw, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, raw[2:])
		}
	}
	return raw
}

type LogStore struct {
	Path string
	db   *sql.DB
}

func OpenLogStore(path string) (*LogStore, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(sqliteSchema); err != nil {
		db.Close()
		return nil, err
	}
	_ = os.Chmod(path, 0o600)
	return &LogStore{Path: path, db: db}, nil
}

func (s *LogStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *LogStore) StartCall(callID, task, outputFormat string, retryOf *string, instructions string, sources []string, answerWords *int) error {
	var sourcesJSON sql.NullString
	if len(sources) > 0 {
		if b, err := json.Marshal(sources); err == nil {
			sourcesJSON = sql.NullString{String: string(b), Valid: true}
		}
	}
	_, err := s.db.Exec(
		`INSERT OR REPLACE INTO calls (
			call_id, pid, task, output_format, retry_of,
			status, started_at, answer_words, sources_json, instructions, response_text
		) VALUES (?, ?, ?, ?, ?, 'running', ?, ?, ?, ?, '')`,
		callID, os.Getpid(), task, outputFormat, retryOf,
		float64(time.Now().UnixNano())/1e9, answerWords, sourcesJSON, clipString(instructions, maxInstructionsChars),
	)
	return err
}

func (s *LogStore) UpdateProgress(callID string, responseText *string, sourceChars *int, workspace *string) error {
	var sets []string
	var args []any
	if responseText != nil {
		sets = append(sets, "response_text = ?", "result_chars = ?")
		args = append(args, clipString(*responseText, maxResponseChars), len(*responseText))
	}
	if sourceChars != nil {
		sets = append(sets, "source_chars = ?")
		args = append(args, *sourceChars)
	}
	if workspace != nil && *workspace != "" {
		sets = append(sets, "workspace = ?")
		args = append(args, *workspace)
	}
	if len(sets) == 0 {
		return nil
	}
	args = append(args, callID)
	_, err := s.db.Exec(
		fmt.Sprintf("UPDATE calls SET %s WHERE call_id = ? AND status = 'running'", strings.Join(sets, ", ")),
		args...,
	)
	return err
}

func (s *LogStore) FinishCall(callID, status string, elapsedMS int, promptTokens, completionTokens, sourceChars, resultChars *int, responseText, errorMessage *string) error {
	var clippedResp any
	if responseText != nil {
		clippedResp = clipString(*responseText, maxResponseChars)
	}
	var clippedErr any
	if errorMessage != nil {
		clippedErr = clipString(*errorMessage, maxErrorChars)
	}
	_, err := s.db.Exec(
		`UPDATE calls SET
			status = ?,
			finished_at = ?,
			elapsed_ms = ?,
			prompt_tokens = COALESCE(?, prompt_tokens),
			completion_tokens = COALESCE(?, completion_tokens),
			source_chars = COALESCE(?, source_chars),
			result_chars = COALESCE(?, result_chars),
			response_text = COALESCE(?, response_text),
			error_message = ?
		WHERE call_id = ?`,
		status, float64(time.Now().UnixNano())/1e9, elapsedMS,
		promptTokens, completionTokens, sourceChars, resultChars,
		clippedResp, clippedErr, callID,
	)
	return err
}

func (s *LogStore) RecordDecision(callID, decision string) error {
	var status string
	err := s.db.QueryRow("SELECT status FROM calls WHERE call_id = ?", callID).Scan(&status)
	if err != nil || status != "ok" {
		return toolErr("Select a successful call from the last 500 calls.")
	}
	_, err = s.db.Exec("UPDATE calls SET decision = ? WHERE call_id = ?", decision, callID)
	return err
}

func (s *LogStore) ReapStaleRunning(maxAgeSec float64) {
	now := float64(time.Now().UnixNano()) / 1e9
	cutoff := now - maxAgeSec
	rows, err := s.db.Query("SELECT call_id, pid, started_at FROM calls WHERE status = 'running'")
	if err != nil {
		return
	}
	type stale struct {
		id      string
		started float64
	}
	var toReap []stale
	for rows.Next() {
		var id string
		var pid sql.NullInt64
		var started float64
		if err := rows.Scan(&id, &pid, &started); err == nil {
			if started < cutoff || !pidAlive(int(pid.Int64)) {
				toReap = append(toReap, stale{id: id, started: started})
			}
		}
	}
	rows.Close()
	for _, r := range toReap {
		elapsedMS := int(math.Round((now - r.started) * 1000))
		_, _ = s.db.Exec(
			`UPDATE calls
			 SET status = 'abandoned',
			     finished_at = ?,
			     elapsed_ms = COALESCE(elapsed_ms, ?),
			     error_message = COALESCE(error_message, 'MCP process exited before completion')
			 WHERE call_id = ? AND status = 'running'`,
			now, elapsedMS, r.id,
		)
	}
}
