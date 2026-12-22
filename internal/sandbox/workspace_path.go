package sandbox

import "github.com/firesidefox/asfar/internal/sandbox/workspace"

// ResolveWorkspacePathIn anchors a relative path at the layout root.
func ResolveWorkspacePathIn(l WorkspaceLayout, value string) string {
	return workspace.ResolvePathIn(l, value)
}
