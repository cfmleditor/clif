package index

import (
	"slices"
	"testing"

	"github.com/cfmleditor/clif/internal/parser"
	"go.lsp.dev/uri"
)

func TestIndexOnDemandIfAbsentDoesNotClobberScannedOrOpenBuffer(t *testing.T) {
	u := uri.URI("file:///app/models/User.cfc")
	editorSrc := `component { function fromEditor() {} }`
	diskSrc := `component { function fromDisk() {} }`

	idx := New()
	idx.IndexParsedFile(u, ParsedFile{
		PR:     parser.Parse(u, editorSrc),
		Disk:   false,
		Writer: 7,
	})

	// A concurrent lazy lookup from disk must not overwrite the editor buffer
	// or demote the file to onDemand.
	idx.IndexOnDemandIfAbsent(u, diskSrc, parser.Parse(u, diskSrc))

	if idx.FunctionInFile(u, "fromEditor") == nil {
		t.Fatal("editor buffer function was clobbered by IndexOnDemandIfAbsent")
	}

	if idx.FunctionInFile(u, "fromDisk") != nil {
		t.Fatal("disk parse overwrote open editor buffer")
	}

	if idx.WrittenByOther(u, 7) {
		t.Fatal("Writer was overwritten by IndexOnDemandIfAbsent")
	}

	if len(idx.FindFilesByBasename("user")) != 1 {
		t.Fatal("scanned file was demoted to onDemand")
	}

	// On an unindexed file, IndexOnDemandIfAbsent still indexes it as onDemand.
	other := uri.URI("file:///app/vendor/Other.cfc")
	idx.IndexOnDemandIfAbsent(other, diskSrc, parser.Parse(other, diskSrc))

	if idx.FunctionInFile(other, "fromDisk") == nil {
		t.Fatal("absent file was not indexed by IndexOnDemandIfAbsent")
	}

	if len(idx.FindFilesByBasename("other")) != 0 {
		t.Fatal("on-demand file leaked into basename search")
	}
}

func TestEntityNamesExcludesOnDemandAndCachesWrittenCasing(t *testing.T) {
	idx := New()

	onDemandURI := uri.URI("file:///app/vendor/Author.cfc")
	onDemandSrc := `<cfcomponent persistent="true" entityname="cbAuthor"></cfcomponent>`
	idx.IndexOnDemand(onDemandURI, onDemandSrc, parser.Parse(onDemandURI, onDemandSrc))

	if got := idx.EntityNames(); len(got) != 0 {
		t.Fatalf("EntityNames leaked on-demand entity: %v", got)
	}

	// A scanned default entity with the same name must not be hidden by an
	// unscanned declared entity of the same name.
	scannedDefaultURI := uri.URI("file:///app/models/cbAuthor.cfc")
	scannedDefaultSrc := `<cfcomponent persistent="true"></cfcomponent>`
	idx.IndexParsed(scannedDefaultURI, scannedDefaultSrc, parser.Parse(scannedDefaultURI, scannedDefaultSrc))

	if got := idx.EntityNames(); !slices.Equal(got, []string{"cbauthor"}) {
		t.Fatalf("EntityNames = %v, want [cbauthor]", got)
	}

	// Scanned declared entity caches its original-cased entityname.
	scannedDeclaredURI := uri.URI("file:///app/models/Post.cfc")
	scannedDeclaredSrc := `<cfcomponent persistent="true" entityname="BlogPost"></cfcomponent>`
	idx.IndexParsed(scannedDeclaredURI, scannedDeclaredSrc, parser.Parse(scannedDeclaredURI, scannedDeclaredSrc))

	if got := idx.EntityWrittenName(scannedDeclaredURI); got != "BlogPost" {
		t.Fatalf("EntityWrittenName = %q, want %q", got, "BlogPost")
	}

	if got := idx.EntityNames(); !slices.Equal(got, []string{"blogpost", "cbauthor"}) {
		t.Fatalf("EntityNames = %v, want [blogpost cbauthor]", got)
	}

	idx.RemoveFile(scannedDeclaredURI)

	if got := idx.EntityWrittenName(scannedDeclaredURI); got != "" {
		t.Fatalf("EntityWrittenName after RemoveFile = %q, want empty", got)
	}
}
