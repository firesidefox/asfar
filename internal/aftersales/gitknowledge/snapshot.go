package gitknowledge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/infrastructure/chunker"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/firesidefox/asfar/internal/utils"
)

var objectID = regexp.MustCompile(`^[0-9a-f]{40}$`)

// privacy.Text treats the Chinese word for "password" followed by any text
// as a possible secret. In paths that would discard the entire 密码安全 module.
// Reject explicit credentials and identifiers here. The publication layer
// independently redacts every title before it can leave the workspace.
// A token may follow Chinese text or an underscore, but the "sk-" suffix
// in English words like "risk-aware" and "disk-cleanup" is not a prefix.
var sensitivePath = regexp.MustCompile(`(?i)@|https?://|(?:密码|口令|密钥|秘钥|账号|客户名|token|passw(?:or)?d|secret|api[_-]?key)\s*[:=：＝]` +
	`|(?:(?:^|[^a-z])sk-|ghp_|github_pat_|AKIA|ASIA)[a-z0-9_-]{12,}|[a-z0-9]{32,}|1[3-9]\d{9}|\d{13,}`)

type file struct {
	path, blob string
	size       int
}

// Use Git plumbing against the local object store. No checkout, filters,
// replacement objects, network fetches or ambient Git credentials.
func git(ctx context.Context, repo string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--git-dir=" + repo, "--no-replace-objects"}, args...)...)
	cmd.Env = []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_NO_LAZY_FETCH=1",
		"GIT_ALLOW_PROTOCOL=", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C"}
	return cmd
}

func documentPath(name string) bool {
	if !strings.HasPrefix(name, "00_产品事实/") && !strings.HasPrefix(name, "10_现场支持/") {
		return false
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".md", ".markdown":
		return safePath(name)
	default:
		return false
	}
}

func safePath(name string) bool {
	if !utf8.ValidString(name) || strings.Contains(name, "\\") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	for _, part := range strings.Split(strings.ToLower(name), "/") {
		if part == "" || strings.HasPrefix(part, ".") {
			return false
		}
		switch part {
		case "20_研发工作", "_素材", "source-material", "uploads", "scripts", "脚本", "agents.md", "agents.override.md", "claude.md", "skill.md":
			return false
		}
	}
	// A filename is visible in search, citations, metadata and the KB tree.
	return !sensitivePath.MatchString(name) && !privacy.HasPrivateAddress(name) && utils.CleanMarkdown(name) == name
}

func checkCommit(ctx context.Context, repo, commit string) error {
	if repo == "" || !objectID.MatchString(commit) {
		return errors.New("expected a local Git repository and a full commit SHA")
	}
	kind, err := git(ctx, repo, "cat-file", "-t", commit).Output()
	if err != nil || string(kind) != "commit\n" {
		return errors.New("Git commit not available locally")
	}
	return nil
}

func list(ctx context.Context, repo, commit string) ([]file, error) {
	if err := checkCommit(ctx, repo, commit); err != nil {
		return nil, err
	}
	return listTree(ctx, repo, commit, documentPath, "00_产品事实/", "10_现场支持/")
}

// Both readers require ordinary, non-executable blobs of bounded size.
// Only the sync reader's documentPath filter decides what can enter a KB.
func listTree(ctx context.Context, repo, commit string, accept func(string) bool, roots ...string) ([]file, error) {
	tree, err := git(ctx, repo, append([]string{"ls-tree", "-rlz", commit, "--"}, roots...)...).Output()
	if err != nil {
		return nil, fmt.Errorf("read Git tree: %w", err)
	}
	var files []file
	for _, line := range bytes.Split(tree, []byte{0}) {
		if len(line) == 0 {
			continue
		}
		header, raw, ok := bytes.Cut(line, []byte{'\t'})
		fields := strings.Fields(string(header))
		if !ok || len(fields) != 4 || !objectID.MatchString(fields[2]) {
			return nil, errors.New("invalid Git tree entry")
		}
		name := string(raw)
		if fields[0] != "100644" || fields[1] != "blob" || !accept(name) {
			continue
		}
		size, err := strconv.Atoi(fields[3])
		if err != nil || size < 0 {
			return nil, errors.New("Git blob size unavailable")
		}
		if size > 0 && size <= 800000 {
			files = append(files, file{name, fields[2], size})
		}
	}
	return files, nil
}

// Read only changed blobs. Bound each batch by the sizes from ls-tree, and
// verify framing before passing a document to the database writer.
func readChanges(ctx context.Context, repo string, files []file, apply func(file, []byte, string) error) error {
	for len(files) > 0 {
		n := min(16, len(files))
		batch := files[:n]
		files = files[n:]
		var input strings.Builder
		for _, f := range batch {
			input.WriteString(f.blob + "\n")
		}
		cmd := git(ctx, repo, "cat-file", "--batch")
		cmd.Stdin = strings.NewReader(input.String())
		out, err := cmd.Output()
		if err != nil {
			return fmt.Errorf("read Git blobs: %w", err)
		}
		for _, f := range batch {
			header := fmt.Sprintf("%s blob %d\n", f.blob, f.size)
			if !bytes.HasPrefix(out, []byte(header)) {
				return errors.New("unexpected Git blob header")
			}
			out = out[len(header):]
			if len(out) <= f.size || out[f.size] != '\n' {
				return errors.New("truncated Git blob")
			}
			raw := out[:f.size]
			out = out[f.size+1:]
			if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 || utf8.RuneCount(raw) > 200000 ||
				bytes.HasPrefix(raw, []byte("version https://git-lfs.github.com/spec/v1")) {
				continue
			}
			// Redact *before* chunking so multi-line credentials cannot straddle chunks.
			body := chunker.NormalizeLineEndings(string(raw))
			if f.path == portTablePath {
				body = localPorts(body)
			}
			body = privacy.RepositoryText(body)
			if strings.TrimSpace(strings.ReplaceAll(body, types.RedactedMemoryPlaceholder, "")) == "" {
				continue
			}
			if err := apply(f, raw, body); err != nil {
				return err
			}
		}
	}
	return nil
}
