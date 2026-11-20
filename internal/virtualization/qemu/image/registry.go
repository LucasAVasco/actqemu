package image

import (
	"fmt"
	"strings"
)

// Spec describes a base runner cloud image in the registry.
type Spec struct {
	Name         string
	OS           string
	Arch         string
	URL          string
	ChecksumURL  string
	ChecksumFile string
	Filename     string
}

// Registry maps GitHub Actions runner labels (e.g. "ubuntu-24.04") to image specifications.
type Registry struct {
	entries map[string]Spec
	aliases map[string]string
}

// DefaultRegistry returns the built-in image registry supporting Ubuntu 24.04 and 22.04 cloud images.
func DefaultRegistry() *Registry {
	r := &Registry{
		entries: make(map[string]Spec),
		aliases: map[string]string{
			"ubuntu-latest": "ubuntu-24.04",
		},
	}

	r.Register(Spec{
		Name:         "ubuntu-24.04",
		OS:           "linux",
		Arch:         "amd64",
		URL:          "https://cloud-images.ubuntu.com/noble/current/noble-server-cloudimg-amd64.img",
		ChecksumURL:  "https://cloud-images.ubuntu.com/noble/current/SHA256SUMS",
		ChecksumFile: "noble-server-cloudimg-amd64.img",
		Filename:     "ubuntu-24.04-amd64.qcow2",
	})

	r.Register(Spec{
		Name:         "ubuntu-22.04",
		OS:           "linux",
		Arch:         "amd64",
		URL:          "https://cloud-images.ubuntu.com/jammy/current/jammy-server-cloudimg-amd64.img",
		ChecksumURL:  "https://cloud-images.ubuntu.com/jammy/current/SHA256SUMS",
		ChecksumFile: "jammy-server-cloudimg-amd64.img",
		Filename:     "ubuntu-22.04-amd64.qcow2",
	})

	return r
}

// Register adds or replaces an image Spec in the registry.
func (r *Registry) Register(spec Spec) {
	r.entries[strings.ToLower(spec.Name)] = spec
}

// Resolve looks up a runner label and returns the corresponding Spec.
func (r *Registry) Resolve(label string) (Spec, error) {
	key := strings.ToLower(strings.TrimSpace(label))
	if alias, ok := r.aliases[key]; ok {
		key = alias
	}
	spec, ok := r.entries[key]
	if !ok {
		return Spec{}, fmt.Errorf("unsupported runner image %q (supported: ubuntu-24.04, ubuntu-22.04, ubuntu-latest)", label)
	}
	return spec, nil
}
