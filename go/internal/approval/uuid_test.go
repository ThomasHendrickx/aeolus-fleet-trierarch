package approval

import (
	"regexp"
	"testing"
)

func TestANewIDIsARandomUUIDOfItsOwn(t *testing.T) {
	pattern := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	first, second := NewUUID(), NewUUID()
	if !pattern.MatchString(first) || first == second {
		t.Fatalf("NewUUID = %q then %q, want two version 4 uuids", first, second)
	}
}
