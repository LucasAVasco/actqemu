package job

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/LucasAVAsco/actqemu/internal/artifacts"
	"github.com/LucasAVAsco/actqemu/internal/cache"
	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	stepexec "github.com/LucasAVAsco/actqemu/internal/runner/step"
)

type builtinKind string

const (
	builtinNone             builtinKind = ""
	builtinCheckout         builtinKind = "checkout"
	builtinUploadArtifact   builtinKind = "upload-artifact"
	builtinDownloadArtifact builtinKind = "download-artifact"
	builtinCache            builtinKind = "cache"
	builtinCacheRestore     builtinKind = "cache-restore"
	builtinCacheSave        builtinKind = "cache-save"
)

type pendingCacheSave struct {
	key   string
	paths []string
}

func detectBuiltinAction(uses string) builtinKind {
	trimmed := strings.ToLower(strings.TrimSpace(uses))
	atIdx := strings.LastIndexByte(trimmed, '@')
	if atIdx != -1 {
		trimmed = trimmed[:atIdx]
	}
	switch trimmed {
	case "actions/checkout":
		return builtinCheckout
	case "actions/upload-artifact":
		return builtinUploadArtifact
	case "actions/download-artifact":
		return builtinDownloadArtifact
	case "actions/cache":
		return builtinCache
	case "actions/cache/restore":
		return builtinCacheRestore
	case "actions/cache/save":
		return builtinCacheSave
	default:
		return builtinNone
	}
}

func runBuiltinAction(
	ctx context.Context,
	kind builtinKind,
	client guestclient.Client,
	artStore *artifacts.Store,
	cacheStore *cache.Store,
	guestWorkspace string,
	with map[string]string,
	out io.Writer,
) (*stepexec.Result, *pendingCacheSave, error) {
	start := time.Now()
	res := &stepexec.Result{
		Status:       stepexec.StatusFailure,
		Outcome:      stepexec.StatusFailure,
		Conclusion:   stepexec.StatusFailure,
		EnvUpdates:   make(map[string]string),
		Outputs:      make(map[string]string),
		StateUpdates: make(map[string]string),
	}

	switch kind {
	case builtinCheckout:
		if repo := strings.TrimSpace(with["repository"]); repo != "" {
			res.Err = fmt.Errorf("cross-repository actions/checkout (repository=%q) is not supported in local mode", repo)
			return res, nil, res.Err
		}
		fmt.Fprintf(out, "[local checkout] using host workspace at %s\n", guestWorkspace)
		res.Status = stepexec.StatusSuccess
		res.Outcome = stepexec.StatusSuccess
		res.Conclusion = stepexec.StatusSuccess
		res.Duration = time.Since(start)
		return res, nil, nil

	case builtinUploadArtifact:
		if artStore == nil {
			res.Err = fmt.Errorf("artifact store is not configured")
			return res, nil, res.Err
		}
		name := with["name"]
		if name == "" {
			name = "artifact"
		}
		patterns := splitLines(with["path"])
		retention, _ := strconv.Atoi(with["retention-days"])
		ifNoFiles := strings.ToLower(strings.TrimSpace(with["if-no-files-found"]))
		if ifNoFiles == "" {
			ifNoFiles = "warn"
		}
		info, err := artStore.Upload(ctx, client, guestWorkspace, name, patterns, retention)
		if err != nil {
			if errors.Is(err, artifacts.ErrNoFilesMatched) && ifNoFiles != "error" {
				if ifNoFiles != "ignore" {
					fmt.Fprintf(out, "[warning] No files were found with the provided path for artifact %q; skipping upload\n", name)
				}
				res.Status = stepexec.StatusSuccess
				res.Outcome = stepexec.StatusSuccess
				res.Conclusion = stepexec.StatusSuccess
				res.Duration = time.Since(start)
				return res, nil, nil
			}
			res.Err = err
			return res, nil, err
		}
		fmt.Fprintf(out, "[local artifact] uploaded %q (%d bytes)\n", info.Name, info.Size)
		res.Outputs["artifact-id"] = info.Name
		res.Outputs["artifact-url"] = info.ArchivePath
		res.Status = stepexec.StatusSuccess
		res.Outcome = stepexec.StatusSuccess
		res.Conclusion = stepexec.StatusSuccess
		res.Duration = time.Since(start)
		return res, nil, nil

	case builtinDownloadArtifact:
		if artStore == nil {
			res.Err = fmt.Errorf("artifact store is not configured")
			return res, nil, res.Err
		}
		name := with["name"]
		targetDir := guestWorkspace
		if p := strings.TrimSpace(with["path"]); p != "" {
			if filepath.IsAbs(p) {
				targetDir = p
			} else {
				targetDir = filepath.ToSlash(filepath.Join(guestWorkspace, p))
			}
		}
		count, err := artStore.Download(ctx, client, targetDir, name)
		if err != nil {
			res.Err = err
			return res, nil, err
		}
		fmt.Fprintf(out, "[local artifact] downloaded %d artifact(s) into %s\n", count, targetDir)
		res.Outputs["download-path"] = targetDir
		res.Status = stepexec.StatusSuccess
		res.Outcome = stepexec.StatusSuccess
		res.Conclusion = stepexec.StatusSuccess
		res.Duration = time.Since(start)
		return res, nil, nil

	case builtinCache, builtinCacheRestore:
		if cacheStore == nil {
			res.Err = fmt.Errorf("cache store is not configured")
			return res, nil, res.Err
		}
		key := strings.TrimSpace(with["key"])
		paths := splitLines(with["path"])
		restoreKeys := splitLines(with["restore-keys"])

		entry, exactHit, found := cacheStore.Lookup(key, restoreKeys)
		if found {
			if err := cacheStore.Restore(ctx, client, guestWorkspace, entry); err != nil {
				res.Err = err
				return res, nil, err
			}
			fmt.Fprintf(out, "[local cache] restored key=%q (exact=%v, %d bytes)\n", entry.Key, exactHit, entry.Size)
			res.Outputs["cache-matched-key"] = entry.Key
		} else {
			fmt.Fprintf(out, "[local cache] cache miss for key=%q\n", key)
		}

		if exactHit {
			res.Outputs["cache-hit"] = "true"
		} else {
			res.Outputs["cache-hit"] = "false"
		}

		var postSave *pendingCacheSave
		if kind == builtinCache && !exactHit && key != "" && len(paths) > 0 {
			postSave = &pendingCacheSave{key: key, paths: paths}
		}

		res.Status = stepexec.StatusSuccess
		res.Outcome = stepexec.StatusSuccess
		res.Conclusion = stepexec.StatusSuccess
		res.Duration = time.Since(start)
		return res, postSave, nil

	case builtinCacheSave:
		if cacheStore == nil {
			res.Err = fmt.Errorf("cache store is not configured")
			return res, nil, res.Err
		}
		key := strings.TrimSpace(with["key"])
		paths := splitLines(with["path"])
		entry, err := cacheStore.Save(ctx, client, guestWorkspace, key, paths)
		if err != nil {
			res.Err = err
			return res, nil, err
		}
		fmt.Fprintf(out, "[local cache] saved key=%q (%d bytes)\n", entry.Key, entry.Size)
		res.Status = stepexec.StatusSuccess
		res.Outcome = stepexec.StatusSuccess
		res.Conclusion = stepexec.StatusSuccess
		res.Duration = time.Since(start)
		return res, nil, nil
	}

	res.Err = fmt.Errorf("unknown built-in action %q", kind)
	return res, nil, res.Err
}

func splitLines(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		s := strings.TrimSpace(line)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}
