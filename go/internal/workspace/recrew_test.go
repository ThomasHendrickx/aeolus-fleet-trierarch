package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
)

// recrewKinds are the two workspaces a repository is made as: a worktree on the host, a clone for a session in a container.
var recrewKinds = []struct {
	name    string
	isClone bool
}{{"a worktree", false}, {"a clone", true}}

// aCrewedShip is a ship folder of aeolus-fleet and tools, both at their origin's main, and the upstream of each.
func aCrewedShip(t *testing.T, isClone bool) (Places, reconciler.Entry, map[string]string) {
	t.Helper()
	places, repositories := shipFolderPlaces(t)
	places.IsClone = isClone
	upstreams := map[string]string{}
	for _, name := range []string{"aeolus-fleet", "tools"} {
		upstreams[name] = withUpstream(t, repositories[name])
	}
	entry := aShipFolderOf(places, "aeolus-fleet", "tools")
	entry.Workspace.Main.Ref, entry.Workspace.SubRepositories[0].Ref = "main", "main"
	if _, err := places.Prepare(entry, "scout"); err != nil {
		t.Fatal(err)
	}
	entry.MadeMain = "aeolus-fleet"
	return places, entry, upstreams
}

// aCommitOnUpstream pushes a new branch of one commit to the upstream, which no clone of it has fetched, and answers the commit.
func aCommitOnUpstream(t *testing.T, upstream string, branch string) string {
	t.Helper()
	other := aCloneAt(t, upstream, filepath.Join(t.TempDir(), "other"))
	gitIn(t, "-C", other, "switch", "-q", "-c", branch)
	commitIn(t, other, branch+".txt")
	gitIn(t, "-C", other, "push", "-q", "origin", branch)
	return revision(t, other, "HEAD")
}

func TestAShipCrewedAgainHasItsMainRepositoryAtTheRefItNamesFetchedFirst(t *testing.T) {
	for _, kind := range recrewKinds {
		for _, named := range []string{"the branch", "the commit"} {
			t.Run(kind.name+" at "+named, func(t *testing.T) {
				places, entry, upstreams := aCrewedShip(t, kind.isClone)
				main := aCommitOnUpstream(t, upstreams["aeolus-fleet"], "next")
				entry.Workspace.Main.Ref = "next"
				if named == "the commit" {
					entry.Workspace.Main.Ref = main
				}

				folder, err := places.Prepare(entry, "scout")
				if err != nil {
					t.Fatal(err)
				}

				if got := revision(t, filepath.Join(folder, MainFolder), "HEAD"); got != main {
					t.Errorf("main/ is at %s, want %s", got, main)
				}
			})
		}
	}
}

func TestAShipIsNotCrewedAgainWhenItsMainRepositoryCannotBeCheckedOutAtTheRefItNames(t *testing.T) {
	cases := []struct {
		name  string
		spoil func(t *testing.T, main string, upstream string, entry *reconciler.Entry)
	}{
		{"a ref origin lacks", func(_ *testing.T, _ string, _ string, entry *reconciler.Entry) {
			entry.Workspace.Main.Ref = "no-such-branch"
		}},
		{"an origin that cannot be fetched", func(t *testing.T, _ string, upstream string, _ *reconciler.Entry) {
			if err := os.RemoveAll(upstream); err != nil {
				t.Fatal(err)
			}
		}},
		{"an uncommitted change in the way", func(t *testing.T, main string, upstream string, entry *reconciler.Entry) {
			aCommitOnUpstream(t, upstream, "next")
			writeIn(t, main, "next.txt", "the session's own\n")
			entry.Workspace.Main.Ref = "next"
		}},
	}
	for _, kind := range recrewKinds {
		for _, each := range cases {
			t.Run(kind.name+" with "+each.name, func(t *testing.T) {
				places, entry, upstreams := aCrewedShip(t, kind.isClone)
				main := filepath.Join(entry.ShipFolder, ShipFolderName, MainFolder)
				was := revision(t, main, "HEAD")
				each.spoil(t, main, upstreams["aeolus-fleet"], &entry)

				_, err := places.Prepare(entry, "scout")

				if want := "check out aeolus-fleet at " + entry.Workspace.Main.Ref + ": git "; err == nil || !strings.HasPrefix(err.Error(), want) {
					t.Errorf("Prepare = %v, want it to start with %q", err, want)
				}
				if got := revision(t, main, "HEAD"); got != was {
					t.Errorf("main/ is at %s, want it left at %s", got, was)
				}
			})
		}
	}
}

func TestAShipCrewedAgainWithNoRefKeepsTheCommitItsMainRepositoryIsAt(t *testing.T) {
	for _, kind := range recrewKinds {
		t.Run(kind.name, func(t *testing.T) {
			places, entry, upstreams := aCrewedShip(t, kind.isClone)
			main := filepath.Join(entry.ShipFolder, ShipFolderName, MainFolder)
			was := revision(t, main, "HEAD")
			aCommitOnUpstream(t, upstreams["aeolus-fleet"], "next")
			entry.Workspace.Main.Ref = ""

			if _, err := places.Prepare(entry, "scout"); err != nil {
				t.Fatal(err)
			}

			if got := revision(t, main, "HEAD"); got != was {
				t.Errorf("main/ is at %s, want it left at %s", got, was)
			}
		})
	}
}

func TestAShipCrewedAgainReusesEachSubRepositoryAsItIs(t *testing.T) {
	cases := []struct {
		name   string
		change func(t *testing.T, upstream string, entry *reconciler.Entry)
	}{
		{"named at a ref with new commits", func(t *testing.T, upstream string, entry *reconciler.Entry) {
			aCommitOnUpstream(t, upstream, "next")
			entry.Workspace.SubRepositories[0].Ref = "next"
		}},
		{"named at a ref origin lacks", func(_ *testing.T, _ string, entry *reconciler.Entry) {
			entry.Workspace.SubRepositories[0].Ref = "no-such-branch"
		}},
		{"whose origin cannot be fetched", func(t *testing.T, upstream string, _ *reconciler.Entry) {
			if err := os.RemoveAll(upstream); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, kind := range recrewKinds {
		for _, each := range cases {
			t.Run(kind.name+" "+each.name, func(t *testing.T) {
				places, entry, upstreams := aCrewedShip(t, kind.isClone)
				tools := filepath.Join(entry.ShipFolder, ShipFolderName, SubRepositoriesFolder, "tools")
				was := revision(t, tools, "HEAD")
				each.change(t, upstreams["tools"], &entry)

				if _, err := places.Prepare(entry, "scout"); err != nil {
					t.Fatal(err)
				}

				if got := revision(t, tools, "HEAD"); got != was {
					t.Errorf("tools is at %s, want it left at %s", got, was)
				}
			})
		}
	}
}

func TestAShipCrewedAgainKeepsAnIgnoredFileTheRefItNamesTracks(t *testing.T) {
	for _, kind := range recrewKinds {
		t.Run(kind.name, func(t *testing.T) {
			places, entry, upstreams := aCrewedShip(t, kind.isClone)
			main := filepath.Join(entry.ShipFolder, ShipFolderName, MainFolder)
			aCommitOnUpstream(t, upstreams["aeolus-fleet"], "next")
			exclude := strings.TrimSpace(gitIn(t, "-C", main, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude"))
			mkdir(t, filepath.Dir(exclude))
			writeIn(t, filepath.Dir(exclude), "exclude", "next.txt\n")
			writeIn(t, main, "next.txt", "the session's own\n")
			entry.Workspace.Main.Ref = "next"

			_, err := places.Prepare(entry, "scout")

			if want := "check out aeolus-fleet at next: git "; err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("Prepare = %v, want it to start with %q", err, want)
			}
			if got, err := os.ReadFile(filepath.Join(main, "next.txt")); err != nil || string(got) != "the session's own\n" {
				t.Errorf("next.txt = %q, %v, want the session's own", got, err)
			}
		})
	}
}

func TestAShipIsNotMovedAwayFromACommitNoBranchTagOrRemoteHas(t *testing.T) {
	for _, kind := range recrewKinds {
		t.Run(kind.name, func(t *testing.T) {
			places, entry, upstreams := aCrewedShip(t, kind.isClone)
			main := filepath.Join(entry.ShipFolder, ShipFolderName, MainFolder)
			commitIn(t, main, "mine.txt")
			mine := revision(t, main, "HEAD")
			aCommitOnUpstream(t, upstreams["aeolus-fleet"], "next")
			entry.Workspace.Main.Ref = "next"

			_, err := places.Prepare(entry, "scout")

			short := strings.TrimSpace(gitIn(t, "-C", main, "rev-parse", "--short", mine))
			want := "check out aeolus-fleet at next: commit " + short + " is on no branch, tag or remote"
			if err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("Prepare = %v, want it to start with %q", err, want)
			}
			if got := revision(t, main, "HEAD"); got != mine {
				t.Errorf("main/ is at %s, want it left at %s", got, mine)
			}
		})
	}
}

// aShipCrewedAgainAtABranch is a ship crewed again at the branch next, which its upstream then deletes.
func aShipCrewedAgainAtABranch(t *testing.T, isClone bool) (Places, reconciler.Entry) {
	t.Helper()
	places, entry, upstreams := aCrewedShip(t, isClone)
	aCommitOnUpstream(t, upstreams["aeolus-fleet"], "next")
	entry.Workspace.Main.Ref = "next"
	if _, err := places.Prepare(entry, "scout"); err != nil {
		t.Fatal(err)
	}
	gitIn(t, "-C", upstreams["aeolus-fleet"], "branch", "-D", "next")
	return places, entry
}

func TestAShipIsNotCrewedAtABranchItsOriginDeletedSinceItsLastCrew(t *testing.T) {
	for _, kind := range recrewKinds {
		for _, local := range []string{"with no local branch", "with a local branch tracking it"} {
			t.Run(kind.name+" "+local, func(t *testing.T) {
				places, entry := aShipCrewedAgainAtABranch(t, kind.isClone)
				if local == "with a local branch tracking it" {
					repository := places.Repositories["aeolus-fleet"]
					gitIn(t, "-C", repository, "branch", "--track", "next", "origin/next")
				}

				_, err := places.Prepare(entry, "scout")

				if want := "check out aeolus-fleet at next: "; err == nil || !strings.HasPrefix(err.Error(), want) {
					t.Errorf("Prepare = %v, want it to start with %q", err, want)
				}
			})
		}
	}
}

func TestAShipLeavesABranchItsOriginDeletedForTheRefItNames(t *testing.T) {
	for _, kind := range recrewKinds {
		t.Run(kind.name, func(t *testing.T) {
			places, entry := aShipCrewedAgainAtABranch(t, kind.isClone)
			entry.Workspace.Main.Ref = "main"

			folder, err := places.Prepare(entry, "scout")
			if err != nil {
				t.Fatal(err)
			}

			want := revision(t, places.Repositories["aeolus-fleet"], "origin/main")
			if got := revision(t, filepath.Join(folder, MainFolder), "HEAD"); got != want {
				t.Errorf("main/ is at %s, want %s", got, want)
			}
		})
	}
}

func TestAShipIsNotCrewedAgainWhenItsOriginNeverAnswersTheFetch(t *testing.T) {
	for _, kind := range recrewKinds {
		t.Run(kind.name, func(t *testing.T) {
			places, entry, _ := aCrewedShip(t, kind.isClone)
			repository := places.Repositories["aeolus-fleet"]
			gitIn(t, "-C", repository, "config", "protocol.ext.allow", "always")
			gitIn(t, "-C", repository, "remote", "set-url", "origin", "ext::sleep 20")
			limit := timeLimit
			timeLimit = 2 * time.Second
			t.Cleanup(func() { timeLimit = limit })
			started := time.Now()

			_, err := places.Prepare(entry, "scout")

			if want := "check out aeolus-fleet at main: git fetch failed: no answer from origin within 2s"; err == nil || err.Error() != want {
				t.Errorf("Prepare = %v, want %q", err, want)
			}
			if took := time.Since(started); took > 10*time.Second {
				t.Errorf("Prepare took %s, want it ended at the deadline", took)
			}
		})
	}
}
