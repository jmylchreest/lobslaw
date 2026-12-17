// Package reviewcheckout materializes a private, disposable GitHub source tree.
package reviewcheckout

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	checkoutPrefix = "review-checkout-"
	stagingName    = ".staging"
	treeName       = "tree"
)

var (
	checkoutName = regexp.MustCompile("^" + checkoutPrefix + "[A-Z2-7]{26,}$")
	fullSHA      = regexp.MustCompile("^[[:xdigit:]]{40}$")
)

type limits struct {
	compressed, decoded, extracted, file int64
	entries, path                        int
	timeout                              time.Duration
}

var defaultLimits = limits{
	compressed: 32 << 20, decoded: 128 << 20, extracted: 96 << 20, file: 8 << 20,
	entries: 20_000, path: 1024, timeout: 45 * time.Second,
}

// Source opens an archive along with the tree SHA from an authenticated commit
// lookup. The source must honor context cancellation, including during reads.
type Source interface {
	OpenCommitArchive(ctx context.Context, owner, repo, sha string) (io.ReadCloser, string, error)
}

// Create publishes a tree beneath an existing, dedicated private destination.
// The caller owns the returned cleanup function and must stop all users of the
// tree before invoking it. The destination and its ancestors are trusted paths.
func Create(ctx context.Context, source Source, repository, sha, destination string) (path string, cleanup func() error, err error) {
	return create(ctx, source, repository, sha, destination, defaultLimits)
}

func create(ctx context.Context, source Source, repository, sha, destination string, limits limits) (_ string, _ func() error, err error) {
	owner, repo, ok := strings.Cut(repository, "/")
	if !ok || owner == "" || repo == "" || strings.Contains(repo, "/") || !fullSHA.MatchString(sha) {
		return "", nil, errors.New("review checkout: owner/repository and full commit SHA required")
	}
	ctx, cancel := context.WithTimeout(ctx, limits.timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	destination, err = filepath.Abs(destination)
	if err != nil {
		return "", nil, err
	}
	root, info, err := openDestination(destination)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = root.Close() }()
	name := checkoutPrefix + rand.Text()
	if err := root.Mkdir(name, 0o700); err != nil {
		return "", nil, fmt.Errorf("review checkout: create workspace: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, root.RemoveAll(name))
		}
	}()
	if err := populate(ctx, source, owner, repo, strings.ToLower(sha), root, name, limits); err != nil {
		if ctx.Err() != nil {
			return "", nil, ctx.Err()
		}
		return "", nil, fmt.Errorf("review checkout: %w", err)
	}
	cleanup := func() error { return cleanCheckout(destination, info, name) }
	return filepath.Join(destination, name, treeName), cleanup, nil
}

func populate(ctx context.Context, source Source, owner, repo, sha string, root *os.Root, name string, limits limits) error {
	staging := filepath.Join(name, stagingName)
	if err := root.Mkdir(staging, 0o700); err != nil {
		return err
	}
	files, err := root.OpenRoot(staging)
	if err != nil {
		return err
	}
	defer func() { _ = files.Close() }()
	body, expectedTree, err := source.OpenCommitArchive(ctx, owner, repo, sha)
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	tree, err := extract(ctx, body, files, limits)
	if err != nil {
		return err
	}
	if !strings.EqualFold(tree, expectedTree) {
		return errors.New("archive differs from the pinned Git tree")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return root.Rename(staging, filepath.Join(name, treeName))
}

func openDestination(path string) (*os.Root, os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return nil, nil, errors.New("review checkout: destination must be a private directory")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		_ = root.Close()
		return nil, nil, errors.New("review checkout: destination changed while opening")
	}
	return root, info, nil
}

func cleanCheckout(destination string, expected os.FileInfo, name string) error {
	root, info, err := openDestination(destination)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if !os.SameFile(info, expected) {
		return errors.New("review checkout: destination changed before cleanup")
	}
	return root.RemoveAll(name)
}

// RemoveLeftovers reaps this package's workspaces from a dedicated destination.
// Call only while the node exclusively owns the destination and no builds or
// readers are active, for example during node startup.
func RemoveLeftovers(destination string) error {
	root, _, err := openDestination(destination)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	var result error
	for {
		entries, err := dir.ReadDir(128)
		for _, entry := range entries {
			if checkoutName.MatchString(entry.Name()) {
				result = errors.Join(result, root.RemoveAll(entry.Name()))
			}
		}
		if err == io.EOF {
			return result
		}
		if err != nil {
			return errors.Join(result, err)
		}
	}
}
