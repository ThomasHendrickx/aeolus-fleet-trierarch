package reconciler

// ReleaseReport is what the trierarch listed before removing the worktree.
type ReleaseReport struct {
	State        string               `json:"state"`
	Repositories []ReleasedRepository `json:"repositories,omitzero"`
	Reason       string               `json:"reason,omitempty"`
}

// ReleasedRepository lists a bounded sample and the full count for one repository.
type ReleasedRepository struct {
	Repository string         `json:"repository"`
	Files      []ReleasedFile `json:"files"`
	Total      int            `json:"total"`
	IsCut      bool           `json:"isCut"`
}

// ReleasedFile names a path relative to its repository and how it changed.
type ReleasedFile struct {
	Path   string `json:"path"`
	Change string `json:"change"`
}
