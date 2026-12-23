package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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

func TestAShipCrewedAgainHasEachRepositoryAtTheRefItNamesFetchedFirst(t *testing.T) {
	for _, kind := range recrewKinds {
		for _, named := range []string{"the branch", "the commit"} {
			t.Run(kind.name+" at "+named, func(t *testing.T) {
				places, entry, upstreams := aCrewedShip(t, kind.isClone)
				main := aCommitOnUpstream(t, upstreams["aeolus-fleet"], "next")
				tools := aCommitOnUpstream(t, upstreams["tools"], "next")
				entry.Workspace.Main.Ref, entry.Workspace.SubRepositories[0].Ref = "next", "next"
				if named == "the commit" {
					entry.Workspace.Main.Ref, entry.Workspace.SubRepositories[0].Ref = main, tools
				}

				folder, err := places.Prepare(entry, "scout")
				if err != nil {
					t.Fatal(err)
				}

				for in, want := range map[string]string{MainFolder: main, filepath.Join(SubRepositoriesFolder, "tools"): tools} {
					if got := revision(t, filepath.Join(folder, in), "HEAD"); got != want {
						t.Errorf("%s is at %s, want %s", in, got, want)
					}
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
