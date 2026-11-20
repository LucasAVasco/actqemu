package resolver

import (
	"fmt"
	"path/filepath"
	"strings"
)

// RefKind classifies a GitHub Actions `uses:` reference.
type RefKind string

const (
	KindLocal  RefKind = "local"
	KindRemote RefKind = "remote"
	KindDocker RefKind = "docker"
)

// ActionRef represents a parsed `uses:` string.
type ActionRef struct {
	Raw       string
	Kind      RefKind
	LocalPath string
	Owner     string
	Repo      string
	Subpath   string
	Ref       string
	Image     string
}

// ParseRef parses a GitHub Actions `uses:` reference into a structured ActionRef.
func ParseRef(uses string) (*ActionRef, error) {
	raw := strings.TrimSpace(uses)
	if raw == "" {
		return nil, fmt.Errorf("empty action reference")
	}

	if strings.HasPrefix(raw, "docker://") {
		img := strings.TrimPrefix(raw, "docker://")
		if img == "" {
			return nil, fmt.Errorf("empty docker image in %q", raw)
		}
		return &ActionRef{
			Raw:   raw,
			Kind:  KindDocker,
			Image: img,
		}, nil
	}

	if raw == "./" || raw == "." || strings.HasPrefix(raw, "./") {
		cleaned := filepath.Clean(raw)
		if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("local action path %q escapes repository root", raw)
		}
		return &ActionRef{
			Raw:       raw,
			Kind:      KindLocal,
			LocalPath: cleaned,
		}, nil
	}

	// Remote reference: owner/repo@ref or owner/repo/subpath@ref
	atIdx := strings.LastIndexByte(raw, '@')
	if atIdx == -1 || atIdx == len(raw)-1 {
		return nil, fmt.Errorf("remote action reference %q must include '@<ref>'", raw)
	}

	repoPart := raw[:atIdx]
	ref := strings.TrimSpace(raw[atIdx+1:])
	if ref == "" || strings.Contains(ref, "..") || strings.ContainsAny(ref, " \t\n\r") {
		return nil, fmt.Errorf("invalid git ref %q in action reference %q", ref, raw)
	}

	segments := strings.Split(repoPart, "/")
	if len(segments) < 2 {
		return nil, fmt.Errorf("remote action reference %q must have format owner/repo[@ref]", raw)
	}
	owner := segments[0]
	repo := segments[1]
	if !isSafeSegment(owner) || !isSafeSegment(repo) {
		return nil, fmt.Errorf("invalid owner/repo in action reference %q", raw)
	}

	var subpath string
	if len(segments) > 2 {
		for _, seg := range segments[2:] {
			if seg == "" || seg == "." || seg == ".." {
				return nil, fmt.Errorf("invalid subpath segment %q in action reference %q", seg, raw)
			}
		}
		subpath = strings.Join(segments[2:], "/")
	}

	return &ActionRef{
		Raw:     raw,
		Kind:    KindRemote,
		Owner:   owner,
		Repo:    repo,
		Subpath: subpath,
		Ref:     ref,
	}, nil
}

// Repository returns "owner/repo" for remote actions, or "" for local/docker.
func (r *ActionRef) Repository() string {
	if r.Kind == KindRemote {
		return r.Owner + "/" + r.Repo
	}
	return ""
}

func isSafeSegment(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	return !strings.ContainsAny(s, "/\\ \t\n\r\x00")
}
