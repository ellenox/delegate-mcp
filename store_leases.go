package main

import (
	"context"
	"os"
	"strconv"
	"time"
)

// AcquireLease enforces a cross-process concurrency limit via SQLite leases.
func (s *LogStore) AcquireLease(ctx context.Context, leaseID string, maxConcurrency int, ttlSec float64) (func(), error) {
	for {
		acquired, err := s.tryAcquireLease(leaseID, maxConcurrency, ttlSec)
		if err != nil {
			return nil, err
		}
		if acquired {
			return func() {
				_, _ = s.db.Exec("DELETE FROM leases WHERE lease_id = ?", leaseID)
			}, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (s *LogStore) tryAcquireLease(leaseID string, maxConcurrency int, ttlSec float64) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	now := float64(time.Now().UnixNano()) / 1e9
	_, _ = tx.Exec("DELETE FROM leases WHERE expires_at < ?", now)
	rows, err := tx.Query("SELECT lease_id, pid FROM leases")
	if err == nil {
		var dead []string
		for rows.Next() {
			var id string
			var pid int
			if err := rows.Scan(&id, &pid); err == nil && !pidAlive(pid) {
				dead = append(dead, id)
			}
		}
		rows.Close()
		for _, id := range dead {
			_, _ = tx.Exec("DELETE FROM leases WHERE lease_id = ?", id)
		}
	}

	var count int
	if err := tx.QueryRow("SELECT COUNT(*) FROM leases").Scan(&count); err != nil {
		return false, err
	}
	if count >= maxConcurrency {
		return false, nil
	}
	if _, err := tx.Exec(
		"INSERT INTO leases (lease_id, pid, acquired_at, expires_at) VALUES (?, ?, ?, ?)",
		leaseID, os.Getpid(), now, now+ttlSec,
	); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *LogStore) GetRetryAt() float64 {
	var raw string
	if err := s.db.QueryRow("SELECT value FROM kv WHERE key = 'retry_at'").Scan(&raw); err != nil {
		return 0
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0
	}
	return v
}

func (s *LogStore) SetRetryAt(ts float64) {
	_, _ = s.db.Exec(
		"INSERT INTO kv (key, value) VALUES ('retry_at', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
		strconv.FormatFloat(ts, 'f', 3, 64),
	)
}
