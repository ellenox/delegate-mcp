package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxContextChars = 262144
	MaxFileBytes    = 2 << 20 // 2 MiB
)

type ToolError struct {
	Msg string
}

func (e *ToolError) Error() string { return e.Msg }

func toolErr(format string, args ...any) error {
	return &ToolError{Msg: fmt.Sprintf(format, args...)}
}

var allowedSourceExts = map[string]bool{
	".ts": true, ".tsx": true, ".mts": true, ".cts": true,
	".js": true, ".jsx": true, ".mjs": true, ".cjs": true,
	".py": true, ".rs": true, ".go": true, ".java": true, ".kt": true, ".kts": true,
	".c": true, ".h": true, ".cpp": true, ".hpp": true, ".cc": true, ".cs": true,
	".rb": true, ".php": true, ".swift": true, ".scala": true, ".lua": true, ".zig": true,
	".svelte": true, ".vue": true, ".astro": true,
	".html": true, ".css": true, ".scss": true, ".less": true,
	".sql": true, ".graphql": true, ".gql": true, ".proto": true,
	".sh": true, ".bash": true, ".zsh": true,
	".md": true, ".mdx": true, ".txt": true, ".rst": true,
	".json": true, ".yaml": true, ".yml": true, ".toml": true, ".csv": true, ".tsv": true, ".xml": true, ".ini": true, ".cfg": true,
	".prisma": true, ".tf": true, ".hcl": true,
}

var scratchExts = map[string]bool{
	".txt": true, ".log": true, ".diff": true, ".patch": true,
}

var blockedDirs = map[string]bool{
	"node_modules": true, "target": true, "dist": true, "build": true, "out": true,
	"__pycache__": true, "vendor": true, "venv": true, "coverage": true,
}

type Source struct {
	Path  string `json:"path"`
	Start int    `json:"start,omitempty"`
	End   *int   `json:"end,omitempty"`
}

func RequireLoopback(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return toolErr("Local sources require a loopback helper endpoint.")
	}
	host := u.Hostname()
	if host != "127.0.0.1" && host != "::1" {
		return toolErr("Local sources require a loopback helper endpoint.")
	}
	return nil
}

func ResolveWorkspace(rawURL string) (string, error) {
	if err := RequireLoopback(rawURL); err != nil {
		return "", err
	}
	configured := envOr("DELEGATE_WORKSPACE", "")
	if configured != "" {
		if !filepath.IsAbs(configured) {
			return "", toolErr("DELEGATE_WORKSPACE must be an absolute path.")
		}
		resolved, err := filepath.EvalSymlinks(configured)
		if err != nil {
			return "", toolErr("Cannot resolve DELEGATE_WORKSPACE: %v", err)
		}
		return resolved, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", toolErr("Local sources require DELEGATE_WORKSPACE or running inside a git repository.")
	}
	if resolved, err := filepath.EvalSymlinks(cwd); err == nil {
		cwd = resolved
	}
	dir := cwd
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", toolErr("Local sources require DELEGATE_WORKSPACE or running inside a git repository.")
}

func invalidPathPart(part string) bool {
	if part == "" || part == "." || part == ".." || strings.HasPrefix(part, ".") || blockedDirs[part] {
		return true
	}
	if strings.ContainsRune(part, '\\') {
		return true
	}
	for _, r := range part {
		if !unicode.IsPrint(r) {
			return true
		}
	}
	return false
}

func openSafeFile(baseDir string, parts []string) (string, error) {
	root, err := os.OpenRoot(baseDir)
	if err != nil {
		return "", toolErr("Cannot read the selected file. Check path, symlinks and encoding.")
	}
	defer root.Close()

	// Verify no intermediate directory or target file is a symlink.
	cur := ""
	for _, part := range parts {
		if cur == "" {
			cur = part
		} else {
			cur = cur + "/" + part
		}
		info, err := root.Lstat(cur)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return "", toolErr("Cannot read the selected file. Check path, symlinks and encoding.")
		}
	}
	info, err := root.Lstat(cur)
	if err != nil || !info.Mode().IsRegular() {
		return "", toolErr("Expected a regular file.")
	}
	f, err := root.Open(cur)
	if err != nil {
		return "", toolErr("Cannot read the selected file. Check path, symlinks and encoding.")
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return "", toolErr("Cannot read the selected file. Check path, symlinks and encoding.")
	}
	if len(data) > MaxFileBytes || bytes.IndexByte(data, 0) >= 0 {
		return "", toolErr("Select a UTF-8 source or log under 2 MiB.")
	}
	if !utf8.Valid(data) {
		return "", toolErr("Cannot read the selected file. Check path, symlinks and encoding.")
	}
	return string(data), nil
}

func ReadSource(rootDir string, name string, scratch bool, allowedRoots []string) (string, error) {
	ext := strings.ToLower(filepath.Ext(name))
	if scratch && filepath.IsAbs(name) {
		rawTmp := os.TempDir()
		tmpRoot, err := filepath.EvalSymlinks(rawTmp)
		if err != nil {
			tmpRoot = rawTmp
		}
		rel, err := filepath.Rel(tmpRoot, name)
		if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			rel, err = filepath.Rel(rawTmp, name)
			if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
				return "", toolErr("Temp log/diff files must be inside the system temp directory or workspace.")
			}
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if len(parts) == 0 || !scratchExts[ext] {
			return "", toolErr("Use a regular .log, .txt, .diff, or .patch file inside the temp directory.")
		}
		for _, p := range parts {
			if invalidPathPart(p) {
				return "", toolErr("Use a regular .log, .txt, .diff, or .patch file inside the temp directory.")
			}
		}
		return openSafeFile(tmpRoot, parts)
	}

	if rootDir == "" {
		return "", toolErr("Repo-relative sources require DELEGATE_WORKSPACE or running inside a git repository.")
	}
	parts := strings.Split(name, "/")
	if len(parts) == 0 || parts[0] == "" {
		return "", toolErr("Use a repo-relative source file or a temp log/diff file.")
	}
	var allowed bool
	var checkedParts []string
	if scratch && scratchExts[ext] {
		allowed = true
		if len(parts) >= 2 && parts[0] == ".tmp" {
			checkedParts = parts[1:]
		} else {
			checkedParts = parts
		}
	} else {
		allowed = allowedSourceExts[ext]
		if allowed && len(allowedRoots) > 0 {
			allowed = false
			for _, r := range allowedRoots {
				if strings.TrimSpace(r) == parts[0] {
					allowed = true
					break
				}
			}
		}
		checkedParts = parts
	}
	if !allowed {
		return "", toolErr("Use a repo-relative source file or a temp log/diff file.")
	}
	for _, p := range checkedParts {
		if invalidPathPart(p) {
			return "", toolErr("Use a repo-relative source file or a temp log/diff file.")
		}
	}
	return openSafeFile(rootDir, parts)
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return []string{""}
	}
	return strings.Split(s, "\n")
}

func Gather(rootDir string, sources []Source, search *string, scratch bool) (string, error) {
	return GatherWithRoots(rootDir, sources, search, scratch, nil)
}

type sourceSizeStat struct {
	path       string
	chars      int
	lines      int
	totalLines int
	start      int
	end        int
}

func formatOverflowError(totalChars int, stats []sourceSizeStat, hasSearch bool) error {
	sort.Slice(stats, func(i, j int) bool {
		if stats[i].chars != stats[j].chars {
			return stats[i].chars > stats[j].chars
		}
		return stats[i].path < stats[j].path
	})
	var b strings.Builder
	fmt.Fprintf(&b, "Sources exceed the %d-character limit (%d chars total):\n", MaxContextChars, totalChars)
	for _, st := range stats {
		label := st.path
		if st.start > 1 || st.end < st.totalLines {
			label = fmt.Sprintf("%s:%d-%d", st.path, st.start, st.end)
		}
		if hasSearch {
			fmt.Fprintf(&b, "  - %s (%d chars, %d matched lines of %d)\n", label, st.chars, st.lines, st.totalLines)
		} else if st.start > 1 || st.end < st.totalLines {
			fmt.Fprintf(&b, "  - %s (%d chars, %d lines of %d)\n", label, st.chars, st.lines, st.totalLines)
		} else {
			fmt.Fprintf(&b, "  - %s (%d chars, %d lines)\n", label, st.chars, st.totalLines)
		}
	}
	b.WriteString("Split into smaller calls, narrow search, or pass start/end line ranges.")
	return toolErr("%s", b.String())
}

func GatherWithRoots(rootDir string, sources []Source, search *string, scratch bool, allowedRoots []string) (string, error) {
	var chunks []string
	var stats []sourceSizeStat
	size := 0
	overflowed := false

	for _, src := range sources {
		if len(src.Path) == 0 || len(src.Path) > 300 {
			return "", toolErr("Source path must be 1-300 characters.")
		}
		start := src.Start
		if start == 0 {
			start = 1
		}
		if start < 1 {
			return "", toolErr("Source start line must be >= 1.")
		}
		if src.End != nil && *src.End < 1 {
			return "", toolErr("Source end line must be >= 1.")
		}
		text, err := ReadSource(rootDir, src.Path, scratch, allowedRoots)
		if err != nil {
			var te *ToolError
			if errors.As(err, &te) {
				return "", err
			}
			return "", toolErr("%v", err)
		}
		lines := splitLines(text)
		end := len(lines)
		if src.End != nil && *src.End < end {
			end = *src.End
		}
		if start > end {
			return "", toolErr("Selected line range is empty.")
		}
		srcChars := 0
		srcLines := 0
		for i := start - 1; i < end; i++ {
			if search != nil && !strings.Contains(lines[i], *search) {
				continue
			}
			row := fmt.Sprintf("%s:%d:%s", src.Path, i+1, lines[i])
			rowLen := len(row) + 1
			srcChars += rowLen
			srcLines++
			size += rowLen
			if size > MaxContextChars {
				if !overflowed {
					overflowed = true
					chunks = nil
				}
				continue
			}
			chunks = append(chunks, row)
		}
		stats = append(stats, sourceSizeStat{
			path:       src.Path,
			chars:      srcChars,
			lines:      srcLines,
			totalLines: len(lines),
			start:      start,
			end:        end,
		})
	}
	if overflowed {
		return "", formatOverflowError(size, stats, search != nil)
	}
	return strings.Join(chunks, "\n"), nil
}
