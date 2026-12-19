package catalog

import (
	"errors"
	"regexp"
	"strings"
)

// Only credential-free HTTPS and the fixed git SSH user are supported.
// The deployment independently restricts hosts at fetch time.
var gitRemote = regexp.MustCompile(`^(?:https://([a-zA-Z0-9][a-zA-Z0-9.-]*)/|git@([a-zA-Z0-9][a-zA-Z0-9.-]*):)([a-zA-Z0-9._/-]+)$`)
var gitPath = regexp.MustCompile(`^[a-zA-Z0-9._/-]+$`)

func validGitPath(path string) bool {
	if len(path) > 512 || !gitPath.MatchString(path) || strings.Contains(path, "..") {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" || part[0] == '.' || strings.HasSuffix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

func ValidGitRef(ref string) bool {
	return (strings.HasPrefix(ref, "refs/heads/") || strings.HasPrefix(ref, "refs/tags/")) && validGitPath(ref)
}

// ReleasePins applies the same constraints before a release is locked and
// before a pull. A single remote ref can resolve to only one commit.
func (p Product) ReleasePins(repository string) (map[string]string, int, error) {
	pins := map[string]string{}
	count := 0
	for _, v := range p.Versions {
		if v.Status == "draft" {
			continue
		}
		for _, m := range v.Modules {
			if m.RepositoryRef != repository {
				continue
			}
			sha := strings.ToLower(m.CommitSHA)
			if !ValidGitRef(m.Ref) || !shaPattern.MatchString(sha) {
				return nil, 0, errors.New("在线仓库的版本模块须填写完整引用 refs/tags/… 或 refs/heads/… 及完整提交 SHA")
			}
			if prior, ok := pins[m.Ref]; ok && prior != sha {
				return nil, 0, errors.New("同一在线仓库的同名 Git 引用必须指向同一提交")
			}
			pins[m.Ref] = sha
			count++
		}
	}
	return pins, count, nil
}

func (r Resource) GitHost() string {
	parts := gitRemote.FindStringSubmatch(r.GitURL)
	if len(parts) != 4 || len(r.GitURL) > 768 || !strings.Contains(parts[3], "/") || !validGitPath(parts[3]) {
		return ""
	}
	return strings.ToLower(parts[1] + parts[2])
}

func (r Resource) ValidRepository() bool {
	if r.Kind != "repository" {
		return r.GitURL == "" && r.GitRef == "" && !r.SourceDisabled
	}
	if r.GitURL == "" {
		return r.GitRef == ""
	}
	return r.GitHost() != "" && (r.GitRef == "" || r.GitRef == "HEAD" || ValidGitRef(r.GitRef))
}
