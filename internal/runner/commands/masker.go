package commands

import (
	"sort"
	"strings"
	"sync"
)

// Masker redacts registered secret values from log output using "***".
type Masker struct {
	mu      sync.RWMutex
	secrets []string
	seen    map[string]struct{}
}

// NewMasker creates a new Masker initialized with initialSecrets.
func NewMasker(initialSecrets ...string) *Masker {
	m := &Masker{
		seen: make(map[string]struct{}),
	}
	for _, s := range initialSecrets {
		m.Add(s)
	}
	return m
}

// Add registers a new secret value to be masked (empty strings are ignored).
// Multiline secrets are also split by line so line-buffered writers cannot leak individual lines.
func (m *Masker) Add(secret string) {
	if secret == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	added := false
	addOne := func(s string) {
		if s == "" {
			return
		}
		if _, ok := m.seen[s]; ok {
			return
		}
		m.seen[s] = struct{}{}
		m.secrets = append(m.secrets, s)
		added = true
	}

	addOne(secret)
	if strings.ContainsAny(secret, "\r\n") {
		normalized := strings.ReplaceAll(secret, "\r\n", "\n")
		for _, line := range strings.Split(normalized, "\n") {
			if line != "" {
				addOne(line)
			}
		}
	}

	if added {
		// Sort longest-first so longer secrets are masked before shorter substrings.
		sort.Slice(m.secrets, func(i, j int) bool {
			return len(m.secrets[i]) > len(m.secrets[j])
		})
	}
}

// Mask replaces all registered secrets in s with "***".
func (m *Masker) Mask(s string) string {
	if s == "" {
		return s
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := s
	for _, sec := range m.secrets {
		out = strings.ReplaceAll(out, sec, "***")
	}
	return out
}
