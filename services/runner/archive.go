package runner

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"path"
	"strings"
	"time"
)

const (
	featureDir      = "pandora-test/feat-test/"
	maxFeatureFile  = 256 << 10
	maxContextBytes = 1 << 30
)

type repackOpts struct {
	WantSHA    string   // the commit the archive must be for ("" = don't verify)
	Dockerfile string   // must exist in the archive
	Touch      []string // empty files to add if the repo does not have them
}

type repackResult struct {
	Feature map[string][]byte // pandora-test/feat-test/*.yaml found in the repo (direct children only, not _templates)
}

// repackTarball turns GitHub's repository tarball (.tar.gz with one top-level folder) into a plain tar of the
// repository root, which is what `docker build -` takes as a build context. It streams: nothing is written to disk.
//
// GitHub puts the exact commit id in the archive's global header; it is checked against WantSHA so a build can
// only ever be of the commit that was approved.
func repackTarball(src io.Reader, dst io.Writer, o repackOpts) (*repackResult, error) {
	zr, err := gzip.NewReader(src)
	if err != nil {
		return nil, fmt.Errorf("repository archive is not a gzip file: %w", err)
	}
	defer zr.Close()
	tr, tw := tar.NewReader(zr), tar.NewWriter(dst)
	res := &repackResult{Feature: map[string][]byte{}}
	seen := map[string]bool{}
	var total int64

	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("reading repository archive: %w", err)
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			if c := h.PAXRecords["comment"]; c != "" && o.WantSHA != "" && c != o.WantSHA {
				return nil, fmt.Errorf("archive is for commit %s, expected %s", c, o.WantSHA)
			}
			continue
		}
		name := stripRoot(h.Name)
		if name == "" {
			continue // the top-level folder itself
		}
		if !safeRel(name) {
			return nil, fmt.Errorf("unsafe path in archive: %q", h.Name)
		}
		nh := *h
		nh.Name = name
		nh.PAXRecords = nil
		if h.Typeflag == tar.TypeLink {
			nh.Linkname = stripRoot(h.Linkname)
		}
		clean := path.Clean(name)
		seen[clean] = true

		if h.Typeflag == tar.TypeReg {
			total += h.Size
			if total > maxContextBytes {
				return nil, fmt.Errorf("repository is larger than %d MB", maxContextBytes>>20)
			}
			if isFeatureFile(clean) && h.Size <= maxFeatureFile {
				data, err := io.ReadAll(io.LimitReader(tr, maxFeatureFile+1))
				if err != nil {
					return nil, err
				}
				res.Feature[clean] = data
				if err := tw.WriteHeader(&nh); err != nil {
					return nil, err
				}
				if _, err := tw.Write(data); err != nil {
					return nil, err
				}
				continue
			}
		}
		if err := tw.WriteHeader(&nh); err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := io.CopyN(tw, tr, h.Size); err != nil {
				return nil, err
			}
		}
	}
	if !seen[path.Clean(o.Dockerfile)] {
		return nil, fmt.Errorf("%s not found in the repository", o.Dockerfile)
	}
	for _, t := range o.Touch {
		t = path.Clean(t)
		if seen[t] {
			continue
		}
		if err := tw.WriteHeader(&tar.Header{Name: t, Mode: 0o644, Typeflag: tar.TypeReg, ModTime: time.Now()}); err != nil {
			return nil, err
		}
	}
	return res, tw.Close()
}

func stripRoot(name string) string {
	_, rest, ok := strings.Cut(name, "/")
	if !ok {
		return ""
	}
	return rest
}

// isFeatureFile matches pandora-test/feat-test/<name>.yaml|yml, excluding names that start with "_" (templates).
func isFeatureFile(p string) bool {
	if !strings.HasPrefix(p, featureDir) {
		return false
	}
	base := strings.TrimPrefix(p, featureDir)
	return !strings.Contains(base, "/") && !strings.HasPrefix(base, "_") &&
		(strings.HasSuffix(base, ".yaml") || strings.HasSuffix(base, ".yml"))
}

// IsFeatureFile reports whether a repo path is a runnable feature test file.
func IsFeatureFile(p string) bool { return isFeatureFile(path.Clean(p)) }
