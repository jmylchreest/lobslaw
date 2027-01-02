package node

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/raft"

	"github.com/jmylchreest/lobslaw/internal/bots"
	"github.com/jmylchreest/lobslaw/internal/console"
	"github.com/jmylchreest/lobslaw/internal/memory"
	"github.com/jmylchreest/lobslaw/internal/skills"
	"github.com/jmylchreest/lobslaw/pkg/types"
)

func prepareReviewSkills(t *testing.T, n *Node) {
	t.Helper()
	n.log = slog.Default()
	n.skillRegistry = skills.NewRegistry(n.log)
	mat, err := skills.NewMaterialiser(t.TempDir(), n.log)
	if err != nil {
		t.Fatal(err)
	}
	n.materialiser = mat
}

func TestReviewProfilePinsAnImportBeforeTheLoaderTicks(t *testing.T) {
	t.Parallel()
	svc, n := skillSvcNode(t, skills.SigningOff, nil)
	prepareReviewSkills(t, n)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(func() {
		cancel()
		n.skillCacheWG.Wait()
	})
	if err := n.startSkillStoreLoader(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ImportSkill(t.Context(), bundleRequest(plainManifest("print('hi')"), "print('hi')")); err != nil {
		t.Fatal(err)
	}
	if _, err := n.skillRegistry.Get("tidy"); !errors.Is(err, skills.ErrSkillNotFound) {
		t.Fatalf("the import already reached the registry: %v", err)
	}
	if version, ok, err := (reviewSkills{n: n}).ProfileVersion("tidy"); err != nil || !ok || version != "1.2.3" {
		t.Fatalf("pin immediately after import: %q, %v, %v", version, ok, err)
	}
	upgrade := strings.Replace(plainManifest("print('hi again')"), "1.2.3", "1.2.4", 1)
	if _, err := svc.ImportSkill(t.Context(), bundleRequest(upgrade, "print('hi again')")); err != nil {
		t.Fatal(err)
	}
	if version, ok, err := (reviewSkills{n: n}).ProfileVersion("tidy"); err != nil || !ok || version != "1.2.4" {
		t.Fatalf("pin immediately after upgrade: %q, %v, %v", version, ok, err)
	}
	if _, ok, err := (reviewSkills{n: n}).ProfileVersion("absent"); err != nil || ok {
		t.Fatalf("missing profile: %v, %v", ok, err)
	}
}

func TestReviewProfileRefreshesOnANodeThatDidNotImport(t *testing.T) {
	t.Parallel()
	leader, leaderTransport := routineRaftNode(t, "skill-leader", true)
	follower, followerTransport := routineRaftNode(t, "skill-follower", false)
	leaderTransport.Connect(followerTransport.LocalAddr(), followerTransport)
	followerTransport.Connect(leaderTransport.LocalAddr(), leaderTransport)
	if err := leader.raft.WaitForLeader(t.Context(), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := leader.raft.Raft.AddNonvoter("skill-follower", followerTransport.LocalAddr(), 0, 5*time.Second).Error(); err != nil {
		t.Fatal(err)
	}
	for _, n := range []*Node{leader, follower} {
		var err error
		n.skillStore, err = memory.NewSkillStore(n.raft, n.store)
		if err != nil {
			t.Fatal(err)
		}
	}
	prepareReviewSkills(t, follower)
	svc := &skillService{store: leader.skillStore, policy: skills.SigningOff}
	follower.skillSigningPolicy = skills.SigningOff
	if _, err := svc.ImportSkill(t.Context(), bundleRequest(plainManifest("print('hi')"), "print('hi')")); err != nil {
		t.Fatal(err)
	}
	waitForRoutineReplication(t, func() bool {
		recs, err := follower.skillStore.Active()
		return err == nil && len(recs) == 1
	})
	if version, ok, err := (reviewSkills{n: follower}).ProfileVersion("tidy"); err != nil || !ok || version != "1.2.3" {
		t.Fatalf("profile on follower: %q, %v, %v", version, ok, err)
	}
}

func TestReviewProfileRefreshFailures(t *testing.T) {
	t.Parallel()
	for _, fault := range []string{"cache", "blob", "signing"} {
		t.Run(fault, func(t *testing.T) {
			t.Parallel()
			svc, n := skillSvcNode(t, skills.SigningOff, nil)
			prepareReviewSkills(t, n)
			resp, err := svc.ImportSkill(t.Context(), bundleRequest(plainManifest("print('hi')"), "print('hi')"))
			if err != nil {
				t.Fatal(err)
			}
			switch fault {
			case "cache":
				if err := os.RemoveAll(n.materialiser.ImportedRoot()); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(n.materialiser.ImportedRoot(), []byte("blocked"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "blob":
				if err := n.store.Delete(memory.BucketSkillBlobs, resp.Skill.Files["handler.py"]); err != nil {
					t.Fatal(err)
				}
			case "signing":
				n.skillSigningPolicy = skills.SigningRequire
				n.skillVerifier = skills.NewVerifier()
			}
			// A cache fault fails the refresh; a skill that cannot be assembled or verified is simply not installed.
			version, ok, err := (reviewSkills{n: n}).ProfileVersion("tidy")
			if wantUnavailable := fault == "cache"; errors.Is(err, console.ErrUnavailable) != wantUnavailable || (!wantUnavailable && err != nil) || ok || version != "" {
				t.Fatalf("failed refresh: %q, %v, %v", version, ok, err)
			}
		})
	}
}

func TestReviewProfileRefreshConcurrentWithTheStoreLoader(t *testing.T) {
	t.Parallel()
	svc, n := skillSvcNode(t, skills.SigningOff, nil)
	prepareReviewSkills(t, n)
	if _, err := svc.ImportSkill(t.Context(), bundleRequest(plainManifest("print('hi')"), "print('hi')")); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for worker := range 8 {
		wg.Go(func() {
			<-start
			for range 10 {
				if worker == 0 {
					if err := n.loadStoredSkills(); err != nil {
						t.Errorf("background load: %v", err)
					}
					continue
				}
				if _, ok, err := (reviewSkills{n: n}).ProfileVersion("absent"); err != nil || ok {
					t.Errorf("refresh on miss: %v, %v", ok, err)
				}
				if version, ok, err := (reviewSkills{n: n}).ProfileVersion("tidy"); err != nil || !ok || version != "1.2.3" {
					t.Errorf("concurrent pin: %q, %v, %v", version, ok, err)
				}
			}
		})
	}
	close(start)
	wg.Wait()
}

func TestReviewStoreErrorsBecomeDefiniteConsoleErrors(t *testing.T) {
	forwarded := fmt.Errorf("%w: %w: limit reached", memory.ErrReviewInvalid, memory.ErrForwardRejected)
	for name, tc := range map[string]struct {
		in   error
		want error
	}{
		"not found":                {memory.ErrReviewNotFound, bots.ErrNotFound},
		"invalid record":           {fmt.Errorf("%w: repositories", memory.ErrReviewInvalid), console.ErrInvalid},
		"leader rejected a write":  {forwarded, console.ErrInvalid},
		"claim conflict":           {fmt.Errorf("%w: stale", memory.ErrClaimConflict), types.ErrConflict},
		"no leader":                {memory.ErrNoLeader, console.ErrUnavailable},
		"leader unreachable":       {fmt.Errorf("%w: dial", memory.ErrForwardUnavailable), console.ErrUnavailable},
		"leadership lost mid-call": {fmt.Errorf("%w: %w", memory.ErrNotLeader, raft.ErrLeadershipLost), console.ErrUnavailable},
	} {
		if got := reviewStoreError(tc.in); !errors.Is(got, tc.want) {
			t.Errorf("%s: %v does not match %v", name, got, tc.want)
		}
	}
	if got := reviewStoreError(nil); got != nil {
		t.Fatalf("nil became %v", got)
	}
	if got := errors.New("disk fault"); reviewStoreError(got) != got {
		t.Fatal("an unclassified fault must pass through unchanged")
	}
	if errors.Is(reviewStoreError(forwarded), console.ErrUnavailable) {
		t.Fatal("a definite rejection must not look retryable")
	}
}
