package review

import (
	"path"
	"regexp"
	"strings"
)

// Files that change how code is built or deployed. A PR touching one of these always needs a human
// to approve it, whatever the AI says: a Dockerfile runs commands, and compose/Kubernetes files change what runs where.
var (
	composeName = regexp.MustCompile(`^(docker-)?compose(\..+)?\.ya?ml$`)
	infraDirs   = map[string]bool{"k8s": true, ".k8s": true, "kube": true, "kubernetes": true, "helm": true, "charts": true, "manifests": true, "kustomize": true}
	infraExts   = map[string]bool{".yaml": true, ".yml": true, ".tpl": true, ".json": true}
	infraNames  = map[string]bool{"chart.yaml": true, "values.yaml": true, "kustomization.yaml": true, "kustomization.yml": true, ".dockerignore": true}
	diffGit     = regexp.MustCompile(`(?m)^diff --git (?:"?a/(.+?)"?) (?:"?b/(.+?)"?)$`)
)

// IsInfraFile reports whether a repo-relative path is a Dockerfile, a compose file or a Kubernetes/Helm manifest.
func IsInfraFile(p string) bool {
	p = strings.ToLower(strings.TrimPrefix(p, "./"))
	base := path.Base(p)
	switch {
	case base == "dockerfile" || strings.HasPrefix(base, "dockerfile.") || strings.HasSuffix(base, ".dockerfile"):
		return true
	case composeName.MatchString(base), infraNames[base]:
		return true
	}
	if infraExts[path.Ext(base)] {
		for _, seg := range strings.Split(path.Dir(p), "/") {
			if infraDirs[seg] {
				return true
			}
		}
	}
	return false
}

// SensitiveFiles lists the infrastructure files a unified diff touches (old or new name, so renames and
// deletions count). The result is sorted by first appearance and has no duplicates.
func SensitiveFiles(diff string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range diffGit.FindAllStringSubmatch(diff, -1) {
		for _, f := range m[1:] {
			if f != "" && !seen[f] && IsInfraFile(f) {
				seen[f] = true
				out = append(out, f)
			}
		}
	}
	return out
}
