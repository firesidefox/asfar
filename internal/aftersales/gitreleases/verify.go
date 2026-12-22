package gitreleases

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
)

var (
	tagRE = regexp.MustCompile(`^refs/tags/[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)
	shaRE = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// Only fixed repository names reach this function. Peel lightweight and
// annotated tags, then read each commit's tree, in one local Git call per repo.
func verify(ctx context.Context, root, name string, pins []catalog.Module) error {
	dir := filepath.Join(root, name+".git")
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return fmt.Errorf("缺少本地裸仓库 %s", name)
	}
	args := []string{"--no-replace-objects", "--git-dir=" + dir, "rev-parse", "--is-bare-repository", "--revs-only"}
	for _, m := range pins {
		if !tagRE.MatchString(m.Ref) || strings.Contains(m.Ref, "..") || !shaRE.MatchString(m.CommitSHA) {
			return fmt.Errorf("%s 包含无效标签或提交 SHA", name)
		}
		args = append(args, m.Ref+"^{commit}", m.CommitSHA+"^{tree}")
	}
	cmd := exec.CommandContext(ctx, "git", append(args, "--")...)
	cmd.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ALLOW_PROTOCOL=",
		"GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0"}
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	fields := strings.Fields(string(out))
	if err != nil || len(fields) != 1+2*len(pins) || fields[0] != "true" {
		return fmt.Errorf("%s 不是有效裸仓库，或本地标签、提交、文件树缺失", name)
	}
	for i, m := range pins {
		if fields[1+2*i] != m.CommitSHA || !shaRE.MatchString(fields[2+2*i]) {
			return fmt.Errorf("%s 的标签 %s 与清单提交不匹配", name, m.Ref)
		}
	}
	return nil
}
