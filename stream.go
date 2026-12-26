package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	thinkOpenRe   = regexp.MustCompile(`(?i)^\s*<think(?:\s[^>]*)?>`)
	thinkCloseRe  = regexp.MustCompile(`(?i)</think\s*>`)
	rawToolCallRe = regexp.MustCompile(`(?i)(?:^|\n)\s*(?:<function_calls>\s*\n\s*<invoke\s+name=|<tool_call>\s*\n?\s*\{|<\|tool_call\|>)`)
	retryOfRe     = regexp.MustCompile(`^[0-9a-f]{12}$`)
)

func EnsureHelperRunning(rawURL string, timeout time.Duration) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return fmt.Errorf("Invalid helper endpoint configuration.")
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), timeout)
	if err != nil {
		return fmt.Errorf("Helper service is not reachable. Start the configured helper service before loading delegate-helper MCP.")
	}
	conn.Close()
	return nil
}

func finalAnswer(text, outputFormat, ctxText string) (string, error) {
	for {
		loc := thinkOpenRe.FindStringIndex(text)
		if loc == nil {
			break
		}
		closeLoc := thinkCloseRe.FindStringIndex(text[loc[1]:])
		if closeLoc == nil {
			return "", toolErr("Helper returned an incomplete response.")
		}
		text = strings.TrimLeft(text[loc[1]+closeLoc[1]:], "\r\n")
	}
	if outputFormat == "code_only" {
		lines := splitLines(strings.TrimSpace(text))
		if len(lines) >= 2 && strings.HasPrefix(lines[0], "```") && strings.HasPrefix(strings.TrimSpace(lines[len(lines)-1]), "```") {
			innerFence := false
			for _, l := range lines[1 : len(lines)-1] {
				if strings.HasPrefix(l, "```") {
					innerFence = true
					break
				}
			}
			if !innerFence {
				text = strings.Join(lines[1:len(lines)-1], "\n")
			}
		}
	}
	if rawToolCallRe.MatchString(text) && !rawToolCallRe.MatchString(ctxText) {
		return "", toolErr("Helper emitted a raw tool call instead of an answer.")
	}
	if strings.TrimSpace(text) == "" {
		return "", toolErr("Helper returned no answer.")
	}
	return text, nil
}

type streamEvent struct {
	Error any `json:"error"`
	Usage *struct {
		PromptTokens     *int `json:"prompt_tokens"`
		CompletionTokens *int `json:"completion_tokens"`
	} `json:"usage"`
	Choices []struct {
		FinishReason *string `json:"finish_reason"`
		Delta        *struct {
			Content any `json:"content"`
		} `json:"delta"`
	} `json:"choices"`
}

func (e *Engine) complete(ctx context.Context, cfg Config, payload map[string]any, callID string, promptToks, compToks **int) (string, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return "", toolErr("Failed to encode request.")
	}
	connectTimeout := time.Duration(math.Min(10.0, cfg.TimeoutSec) * float64(time.Second))
	transport := &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout: connectTimeout,
		}).DialContext,
	}
	client := &http.Client{Transport: transport}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.HelperURL, bytes.NewReader(body))
	if err != nil {
		return "", toolErr("Invalid helper request.")
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return "", context.DeadlineExceeded
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return "", e.markUnavailable(cfg, "connection failed")
		}
		var opErr *net.OpError
		if errors.As(err, &opErr) && opErr.Op == "dial" {
			return "", e.markUnavailable(cfg, "connection failed")
		}
		return "", toolErr("Helper request interrupted. Finish this task inline.")
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		if resp.StatusCode == 502 || resp.StatusCode == 503 || resp.StatusCode == 504 {
			return "", e.markUnavailable(cfg, fmt.Sprintf("HTTP %d", resp.StatusCode))
		}
		return "", toolErr("Helper returned HTTP %d.", resp.StatusCode)
	}

	var chunks strings.Builder
	reader := bufio.NewReader(resp.Body)
	lastFlush := time.Now()
	for {
		line, readErr := reader.ReadString('\n')
		if readErr != nil && readErr != io.EOF {
			if errors.Is(readErr, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return "", context.DeadlineExceeded
			}
			return "", toolErr("Helper request interrupted. Finish this task inline.")
		}
		trimmedLine := strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(trimmedLine, "data:") {
			raw := strings.TrimSpace(trimmedLine[5:])
			if raw != "" {
				if raw == "[DONE]" {
					return chunks.String(), nil
				}
				var ev streamEvent
				if err := json.Unmarshal([]byte(raw), &ev); err != nil {
					return "", toolErr("Invalid helper stream event.")
				}
				if ev.Usage != nil {
					if ev.Usage.PromptTokens != nil && *ev.Usage.PromptTokens >= 0 {
						v := *ev.Usage.PromptTokens
						*promptToks = &v
					}
					if ev.Usage.CompletionTokens != nil && *ev.Usage.CompletionTokens >= 0 {
						v := *ev.Usage.CompletionTokens
						*compToks = &v
					}
				}
				if ev.Error != nil {
					return "", toolErr("Helper reported a streaming error.")
				}
				if len(ev.Choices) > 0 {
					ch := ev.Choices[0]
					if ch.FinishReason != nil {
						if *ch.FinishReason == "length" {
							return "", toolErr("Helper hit max_tokens. Narrow context or split the task.")
						}
						if *ch.FinishReason != "stop" {
							return "", toolErr("Helper stopped without a complete text answer.")
						}
					}
					if ch.Delta != nil && ch.Delta.Content != nil {
						s, ok := ch.Delta.Content.(string)
						if !ok {
							return "", toolErr("Helper returned non-text content.")
						}
						chunks.WriteString(s)
						if e.store != nil && time.Since(lastFlush) >= 500*time.Millisecond {
							lastFlush = time.Now()
							partial := chunks.String()
							_ = e.store.UpdateProgress(callID, &partial, nil, nil)
						}
					}
				}
			}
		}
		if readErr == io.EOF {
			break
		}
	}
	return "", toolErr("Helper disconnected before completion.")
}
