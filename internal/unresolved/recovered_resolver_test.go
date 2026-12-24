package unresolved

import (
	"testing"

	"github.com/cfmleditor/clif/internal/resolve"
	"github.com/cfmleditor/clif/internal/vfs"
)

// Choosing a file's resolver runs on the scan's worker too.
func TestAPanicChoosingAResolverIsThatFilesFailure(t *testing.T) {
	opt := &Options{ResolverFor: func(*resolve.Resolver, string) *resolve.Resolver { panic("boom") }}

	if _, _, _, err := scanFileRecovered(vfs.OS{}, nil, "x.cfc", opt); err == nil {
		t.Error("the file reads as scanned")
	}
}
