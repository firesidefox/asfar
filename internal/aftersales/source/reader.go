// Package source locates literal text in locally provisioned Git snapshots.
// Only the approved file leaf and line number cross the reader boundary.
package source

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"golang.org/x/net/html"
	"golang.org/x/text/encoding/simplifiedchinese"
)

type ContextLocation struct {
	Location
	Excerpt string `json:"excerpt"`
}

// A field can be hundreds of lines below its accordion or tab header.
// Recover static ancestor captions from the actual Vue template instead
// of assuming that a nearby developer comment names a visible panel.
func vuePanelContext(lines []string, line int) string {
	if line < 1 || line > len(lines) {
		return ""
	}
	type panel struct{ tag, caption, condition string }
	var stack []panel
	tokens := html.NewTokenizer(strings.NewReader(strings.Join(lines[:line], "\n")))
	for {
		typ := tokens.Next()
		if typ == html.ErrorToken {
			break
		}
		if typ != html.StartTagToken && typ != html.EndTagToken {
			continue
		}
		token := tokens.Token()
		if token.Data != "el-collapse-item" && token.Data != "el-tab-pane" && token.Data != "template" {
			continue
		}
		if typ == html.EndTagToken {
			if len(stack) > 0 && stack[len(stack)-1].tag == token.Data {
				stack = stack[:len(stack)-1]
			}
			continue
		}
		p := panel{tag: token.Data}
		for _, attr := range token.Attr {
			if token.Data == "el-collapse-item" && attr.Key == "title" || token.Data == "el-tab-pane" && attr.Key == "label" {
				p.caption = strings.TrimSpace(attr.Val)
			}
			if attr.Key == "v-if" && len(attr.Val) <= 160 {
				p.condition = strings.TrimSpace(attr.Val)
			}
		}
		stack = append(stack, p)
	}
	var captions, conditions []string
	for _, p := range stack {
		if p.caption != "" {
			captions = append(captions, p.caption)
		}
		if p.condition != "" {
			conditions = append(conditions, p.condition)
		}
	}
	if len(captions) == 0 {
		return ""
	}
	context := "实际界面父级区块（模板静态标题）：" + strings.Join(captions, " → ") + "\n"
	if len(conditions) != 0 {
		context += "父级显示条件（模板表达式）：" + strings.Join(conditions, "；") + "\n"
	}
	return context
}

type Location struct {
	File string `json:"file"`
	Line int    `json:"line"`
}

func (l Location) Valid() bool {
	return l.Line > 0 && leaf.MatchString(l.File) && !sensitive.MatchString(l.File) && privacy.Text(l.File) == l.File
}

type Reader struct{ root, git string }

var (
	unavailable  = errors.New("只读源码快照不可用")
	repository   = regexp.MustCompile(`^(nsag|console|trp|vpn|rms|pps|kms|netman|dms|tunnel-proxy|ipsecvpn)$`)
	snapshotRepo = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,79}$`)
	commit       = regexp.MustCompile(`^([a-f0-9]{40}|[a-f0-9]{64})$`)
	leaf         = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,79}\.[a-z0-9]+$`)
	sensitive    = regexp.MustCompile(`(?i)password|passwd|secret|credential|private[_-]?key|api[_-]?key|access[_-]?token|[a-f0-9]{24,}|[0-9]{10,}`)
)

// ValidCommit accepts complete Git object IDs, never refs or abbreviations.
func ValidCommit(sha string) bool { return commit.MatchString(sha) }

func New(root string) (*Reader, error) {
	git, err := exec.LookPath("git")
	if err != nil || !filepath.IsAbs(root) || !directory(root) {
		return nil, unavailable
	}
	return &Reader{root, git}, nil
}

func directory(p string) bool {
	info, err := os.Lstat(p)
	return err == nil && info.IsDir()
}

// Keep git away from the mirror's config, hooks, refs, replacement objects,
// filters and remote helpers. Only objects from the approved mirror are read.
func (r *Reader) Read(ctx context.Context, module catalog.Module, query string) ([]Location, error) {
	if !repository.MatchString(module.RepositoryRef) {
		return nil, unavailable
	}
	return r.read(ctx, module.RepositoryRef, strings.ToLower(module.CommitSHA), query, false)
}

// ReadPinnedSnapshot uses the separate content-addressed mirror layout.
// A snapshot pin cannot select a release mirror or a branch.
// ReadContext reads bounded context only around matches found in the exact
// configured release. The repository path is never returned.
func (r *Reader) ReadContext(ctx context.Context, module catalog.Module, query string) ([]ContextLocation, error) {
	if !repository.MatchString(module.RepositoryRef) {
		return nil, unavailable
	}
	var hits []ContextLocation
	_, err := r.read(ctx, module.RepositoryRef, strings.ToLower(module.CommitSHA), query, false, &hits)
	return hits, err
}

func (r *Reader) ReadPinnedSnapshot(ctx context.Context, name, sha, query string) ([]Location, error) {
	if query == "" {
		return nil, unavailable
	}
	return r.read(ctx, name, sha, query, true)
}

// ErrPinnedSnapshot distinguishes a missing pin from a rejected query.
var ErrPinnedSnapshot = errors.New("源码快照已不可读")

// ErrNoSourceFiles requires a readable commit. It says nothing about the
// product or about files outside this reader's supported text formats.
var ErrNoSourceFiles = errors.New("当前快照没有可检索的源码文本")

// Check the installer-owned snapshot ref without loading mirror configuration.
// Only the manifest's full commit ID is ever used to read objects.
func (r *Reader) matchesPin(name, sha string) bool {
	if !snapshotRepo.MatchString(name) {
		return false
	}
	repo := filepath.Join(r.root, name+"-"+sha+".git")
	if !directory(repo) || !directory(filepath.Join(repo, "refs")) || !directory(filepath.Join(repo, "refs", "heads")) {
		return false
	}
	ref := filepath.Join(repo, "refs", "heads", "snapshot")
	if info, err := os.Lstat(ref); !os.IsNotExist(err) {
		if err != nil || !info.Mode().IsRegular() || info.Size() > 66 {
			return false
		}
		data, err := os.ReadFile(ref)
		return err == nil && strings.TrimSpace(string(data)) == sha
	}
	// A packed mirror may no longer have a loose ref.
	packed := filepath.Join(repo, "packed-refs")
	info, err := os.Lstat(packed)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return false
	}
	data, err := os.ReadFile(packed)
	return err == nil && bytes.Contains(append([]byte{'\n'}, data...), []byte("\n"+sha+" refs/heads/snapshot\n"))
}

// CheckPinnedSnapshot distinguishes a readable but unsearchable tree from
// a missing pin. Neither one can authorize a shared-component lookup.
func (r *Reader) CheckPinnedSnapshot(ctx context.Context, name, sha string) error {
	_, err := r.read(ctx, name, sha, "", true)
	return err
}

func (r *Reader) read(ctx context.Context, repoName, sha, query string, pinned bool, snippets ...*[]ContextLocation) ([]Location, error) {
	probe := pinned && query == ""
	n := utf8.RuneCountInString(query)
	if !ValidCommit(sha) || !probe && (n < 2 || n > 128 || strings.TrimSpace(query) != query ||
		strings.IndexFunc(query, unicode.IsControl) >= 0 || privacy.Text(query) != query) {
		return nil, unavailable
	}
	missing := unavailable
	legacy := false
	if pinned {
		if !r.matchesPin(repoName, sha) {
			return nil, ErrPinnedSnapshot
		}
		missing = ErrPinnedSnapshot
		legacy = repoName == "sslclient" || repoName == "PMEngine" || repoName == "PM_USBkey" || repoName == "net_blocker"
		repoName += "-" + sha
	}
	repo := filepath.Join(r.root, repoName+".git")
	objects := filepath.Join(repo, "objects")
	config := filepath.Join(repo, "config")
	info, err := os.Lstat(config)
	if err != nil || !info.Mode().IsRegular() || !directory(repo) || !directory(objects) {
		return nil, missing
	}
	for _, file := range []string{"alternates", "http-alternates"} {
		if _, err := os.Lstat(filepath.Join(objects, "info", file)); !os.IsNotExist(err) {
			return nil, missing
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	pinFailure := func() error {
		if ctx.Err() != nil {
			return unavailable
		}
		return missing
	}
	scratch, err := os.MkdirTemp("", "tmp-"+time.Now().Format("20060102")+"-support-source-*")
	if err != nil {
		return nil, unavailable
	}
	defer os.RemoveAll(scratch)
	command := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, r.git, args...)
		cmd.Dir = scratch
		cmd.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ATTR_NOSYSTEM=1",
			"GIT_ALLOW_PROTOCOL=", "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1"}
		return cmd
	}
	if b, err := command("config", "--no-includes", "--file", config, "--bool", "--get", "core.bare").Output(); err != nil || string(b) != "true\n" {
		return nil, pinFailure()
	}
	format := "sha1"
	if len(sha) == 64 {
		format = "sha256"
	}
	if command("init", "--quiet", "--bare", "--template=", "--object-format="+format).Run() != nil {
		return nil, unavailable
	}
	git := func(args ...string) *exec.Cmd {
		cmd := command(args...)
		cmd.Env = append(cmd.Env, "GIT_DIR="+scratch, "GIT_OBJECT_DIRECTORY="+objects)
		return cmd
	}
	if b, err := git("cat-file", "-t", sha).Output(); err != nil || string(b) != "commit\n" {
		return nil, pinFailure()
	}
	// git grep can silently skip a missing blob. Check object connectivity
	// against only this tree, not the absent parents of a shallow commit.
	checkTree := func() error {
		return git("rev-list", "--objects", "--no-object-names", "--missing=error", sha+"^{tree}").Run()
	}
	if pinned && checkTree() != nil {
		return nil, pinFailure()
	}
	paths := []string{sha, "--"}
	formats := "c h cc cpp cxx hpp go java kt scala js mjs jsx ts tsx vue php py sh bash lua rs rb cs swift"
	if len(snippets) > 0 {
		// Read-only implementation verification also needs release defaults,
		// UI resources and generated service configuration templates.
		formats += " yaml yml json toml xml properties conf tpl tmpl"
	}
	for _, ext := range strings.Fields(formats) {
		paths = append(paths, "*."+ext)
	}
	// Test the same paths and binary policy as the literal search, without
	// returning filenames or text. A failed command is not an empty tree.
	checkText := func() error {
		cmd := git(append([]string{"grep", "--threads=1", "-I", "-q", "--no-textconv", "-e", "."}, paths...)...)
		if err := cmd.Run(); err != nil {
			if ctx.Err() == nil && cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 1 {
				return ErrNoSourceFiles
			}
			return unavailable
		}
		return nil
	}
	if probe {
		return nil, checkText()
	}
	// -o emits only the caller's literal, never surrounding code or comments.
	args := []string{"grep", "--threads=1", "-F", "-I", "-n", "-H", "-o", "-z", "--no-color", "--no-textconv", "-e", query}
	// Some older SSLClient C++ sources store Chinese log literals in GBK.
	alternate := query
	if legacy {
		if gbk, err := simplifiedchinese.GBK.NewEncoder().String(query); err == nil && gbk != query {
			alternate = gbk
			args = append(args, "-e", gbk)
		}
	}
	cmd := git(append(args, paths...)...)
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return nil, unavailable
	}
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(out, limit))
	if len(data) == limit {
		_ = out.Close()
	}
	wait := cmd.Wait()
	if err != nil || ctx.Err() != nil || len(data) < limit && wait != nil && !(cmd.ProcessState.ExitCode() == 1 && len(data) == 0) {
		return nil, unavailable
	}
	if len(data) == 0 {
		if !pinned && checkTree() != nil {
			return nil, unavailable
		}
		return nil, checkText()
	}
	var found []Location
	for len(data) > 0 && len(found) < 5 {
		// -z separates the path and line with NUL, even for hostile filenames.
		file, rest, ok := bytes.Cut(data, []byte{0})
		number, rest, numbered := bytes.Cut(rest, []byte{0})
		match, tail, complete := bytes.Cut(rest, []byte{'\n'})
		if !ok || !numbered || !complete {
			break
		}
		data = tail
		name := path.Base(string(file))
		line, err := strconv.Atoi(string(number))
		if !bytes.HasPrefix(file, []byte(sha+":")) || (string(match) != query && string(match) != alternate) || err != nil || line <= 0 {
			return nil, unavailable
		}
		name = strings.TrimPrefix(name, sha+":")
		loc := Location{name, line}
		if loc.Valid() && (len(found) == 0 || found[len(found)-1] != loc) {
			found = append(found, loc)
			if len(snippets) > 0 && len(*snippets[0]) < 3 && !slices.ContainsFunc(*snippets[0], func(previous ContextLocation) bool {
				return previous.File == loc.File && loc.Line >= previous.Line && loc.Line-previous.Line <= 24
			}) {
				ref := string(file)
				size, err := git("cat-file", "-s", ref).Output()
				n, parseErr := strconv.Atoi(strings.TrimSpace(string(size)))
				if err == nil && parseErr == nil && n > 0 && n <= 512<<10 {
					blob, err := git("cat-file", "blob", ref).Output()
					if err == nil && len(blob) == n {
						if !utf8.Valid(blob) && legacy {
							blob, _ = simplifiedchinese.GBK.NewDecoder().Bytes(blob)
						}
						if utf8.Valid(blob) {
							lines := strings.Split(string(blob), "\n")
							if line <= len(lines) {
								start, end := max(0, line-56), min(len(lines), line+24)
								excerptText := strings.Join(lines[start:end], "\n")
								if strings.EqualFold(path.Ext(loc.File), ".vue") {
									excerptText = vuePanelContext(lines, line) + excerptText
								}
								excerpt := privacy.RepositoryText(excerptText)
								runes := []rune(excerpt)
								if len(runes) > 6500 {
									runes = runes[:6500]
								}
								if strings.TrimSpace(string(runes)) != "" {
									*snippets[0] = append(*snippets[0], ContextLocation{loc, string(runes)})
								}
							}
						}
					}
				}
			}
		}
	}
	return found, nil
}
