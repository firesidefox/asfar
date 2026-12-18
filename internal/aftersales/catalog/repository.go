package catalog

import (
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
