package cloudinit

import (
	"bytes"
	"fmt"
	"os"
	"strings"

	"github.com/kdomanski/iso9660"
)

// SeedConfig defines the parameters embedded in a NoCloud cloud-init seed ISO.
type SeedConfig struct {
	InstanceID     string
	Hostname       string
	GuestAgentPath string
	VsockPort      uint32
	SwapSize       string
}

// BuildMetaData generates the NoCloud meta-data YAML content.
func BuildMetaData(cfg SeedConfig) string {
	hostname := cfg.Hostname
	if hostname == "" {
		hostname = "actqemu-runner"
	}
	return fmt.Sprintf("instance-id: %s\nlocal-hostname: %s\n", cfg.InstanceID, hostname)
}

// BuildUserData generates the cloud-config user-data YAML that creates the unprivileged
// runner user, installs actqemu-guest-agent from the cidata seed ISO, and starts it via systemd.
func BuildUserData(cfg SeedConfig) string {
	port := cfg.VsockPort
	if port == 0 {
		port = 50051
	}
	swapSize := strings.TrimSpace(cfg.SwapSize)
	if swapSize == "" {
		swapSize = "2G"
	}

	swapCmd := ""
	if swapSize != "0" && !strings.EqualFold(swapSize, "none") {
		swapCmd = fmt.Sprintf(`  - |
    if ! swapon --show | grep -q .; then
      fallocate -l %s /swapfile 2>/dev/null || dd if=/dev/zero of=/swapfile bs=1M count=2048 status=none
      chmod 600 /swapfile
      mkswap /swapfile >/dev/null
      swapon /swapfile
    fi
`, swapSize)
	}

	return fmt.Sprintf(`#cloud-config
package_update: false
package_upgrade: false
ssh_pwauth: false

users:
  - name: runner
    shell: /bin/bash
    groups: [sudo]
    sudo: ALL=(ALL) NOPASSWD:ALL
    lock_passwd: true

write_files:
  - path: /etc/systemd/system/actqemu-guest-agent.service
    permissions: '0644'
    content: |
      [Unit]
      Description=actqemu Guest Agent
      After=local-fs.target

      [Service]
      Type=simple
      User=runner
      Group=runner
      OOMScoreAdjust=-500
      ManagedOOMPreference=omit
      ExecStart=/usr/local/bin/actqemu-guest-agent --vsock-port %d --allowed-roots /home/runner,/tmp/actqemu --default-root /home/runner/work
      Restart=always
      RestartSec=1

      [Install]
      WantedBy=multi-user.target

runcmd:
  - mkdir -p /home/runner/work /tmp/actqemu /opt/hostedtoolcache /mnt/cidata
  - chown -R runner:runner /home/runner/work /tmp/actqemu /opt/hostedtoolcache
%s  - |
    set -e
    DEV="$(blkid -t LABEL=CIDATA -o device || blkid -t LABEL=cidata -o device || true)"
    if [ -n "$DEV" ]; then
      mount -o ro "$DEV" /mnt/cidata
      if [ -f /mnt/cidata/agent ]; then
        install -m 0755 /mnt/cidata/agent /usr/local/bin/actqemu-guest-agent
      elif [ -f /mnt/cidata/AGENT ]; then
        install -m 0755 /mnt/cidata/AGENT /usr/local/bin/actqemu-guest-agent
      else
        echo "actqemu guest agent binary not found on cidata volume" >&2
        ls -la /mnt/cidata >&2
        exit 1
      fi
      umount /mnt/cidata
      systemctl daemon-reload
      systemctl enable actqemu-guest-agent.service
      systemctl restart actqemu-guest-agent.service
    else
      echo "cidata device not found" >&2
      exit 1
    fi
`, port, swapCmd)
}

// CreateSeedISO builds a NoCloud ISO9660 image containing meta-data, user-data,
// and the statically compiled actqemu-guest-agent binary.
func CreateSeedISO(outputPath string, cfg SeedConfig) error {
	if strings.TrimSpace(cfg.InstanceID) == "" {
		return fmt.Errorf("cloud-init instance ID must not be empty")
	}
	if strings.TrimSpace(cfg.GuestAgentPath) == "" {
		return fmt.Errorf("guest agent binary path must not be empty")
	}

	agentFile, err := os.Open(cfg.GuestAgentPath)
	if err != nil {
		return fmt.Errorf("opening guest agent binary %q: %w", cfg.GuestAgentPath, err)
	}
	defer agentFile.Close()

	writer, err := iso9660.NewWriter()
	if err != nil {
		return fmt.Errorf("creating iso9660 writer: %w", err)
	}
	defer writer.Cleanup()

	metaData := BuildMetaData(cfg)
	userData := BuildUserData(cfg)

	if err := writer.AddFile(bytes.NewReader([]byte(metaData)), "meta-data"); err != nil {
		return fmt.Errorf("adding meta-data to seed ISO: %w", err)
	}
	if err := writer.AddFile(bytes.NewReader([]byte(userData)), "user-data"); err != nil {
		return fmt.Errorf("adding user-data to seed ISO: %w", err)
	}
	if err := writer.AddFile(agentFile, "agent"); err != nil {
		return fmt.Errorf("adding guest agent binary to seed ISO: %w", err)
	}

	outFile, err := os.OpenFile(outputPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("creating seed ISO file %q: %w", outputPath, err)
	}
	defer outFile.Close()

	if err := writer.WriteTo(outFile, "cidata"); err != nil {
		return fmt.Errorf("writing seed ISO %q: %w", outputPath, err)
	}
	return nil
}
