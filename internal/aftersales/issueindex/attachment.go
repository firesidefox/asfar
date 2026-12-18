package issueindex

import (
	"context"
	_ "embed"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// KWS's --include-files writes EVERY file to disk. This embedded reader uses
// the same installed KWS client, but selects one bounded text stream instead.
//
//go:embed attachment.py
var attachmentScript string

var redmineEnvironment = regexp.MustCompile(`^environments-v[0-9]+/redmine-[0-9a-f]{16}/bin/python$`)

func readAttachment(ctx context.Context, path, home string, id, project int, name string) (string, string) {
	if path != filepath.Join(home, ".local/bin/kws") {
		return "", "not_read"
	}
	var uv string
	for _, bin := range []string{"/opt/homebrew/bin/uv", "/usr/local/bin/uv", "/usr/bin/uv", filepath.Join(home, ".local/bin/uv")} {
		if st, err := os.Stat(bin); err == nil && st.Mode().IsRegular() && st.Mode().Perm()&0022 == 0 && st.Mode().Perm()&0111 != 0 {
			uv = bin
			break
		}
	}
	if uv == "" {
		return "", "not_read"
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	// Resolve only the existing environment of the installed Redmine CLI.
	// Never install packages, guess a cache entry or import from the workspace.
	module := filepath.Join(home, ".agents/skills/kws/scripts/modules/redmine.py")
	find := kwsCommand(ctx, home, uv, "python", "find", "--offline", "--no-config", "--script", module)
	var interpreter boundedOutput
	find.Stdout = &interpreter
	if find.Run() != nil {
		return "", "not_read"
	}
	python := strings.TrimSpace(interpreter.buf.String())
	rel, err := filepath.Rel(filepath.Join(home, ".cache/uv"), python)
	if err != nil || !redmineEnvironment.MatchString(rel) || filepath.Clean(python) != python {
		return "", "not_read"
	}
	cmd := kwsCommand(ctx, home, python, "-I", "-B", "-", strconv.Itoa(id), strconv.Itoa(project))
	cmd.Env = append(cmd.Env, "WEKNORA_LOG_NAME="+name)
	cmd.Stdin = strings.NewReader(attachmentScript)
	var out boundedOutput
	cmd.Stdout = &out
	var result struct{ State, Text string }
	if cmd.Run() != nil || ctx.Err() != nil || json.Unmarshal(out.buf.Bytes(), &result) != nil {
		return "", "unavailable"
	}
	switch result.State {
	case "read":
		if len(result.Text) <= 65536 && !strings.ContainsRune(result.Text, 0) {
			return result.Text, "read"
		}
	case "not_read", "forbidden":
		return "", result.State
	}
	return "", "unavailable"
}
