package files

import (
	"testing"
)

func names(l Listing) []string {
	out := make([]string, len(l.Items))
	for i, f := range l.Items {
		out[i] = f.Name
	}
	return out
}

func kindListing(asc bool) Listing {
	mk := func(name string, dir bool) *FileInfo { return &FileInfo{Name: name, IsDir: dir} }
	return Listing{
		Items: []*FileInfo{
			mk("b.png", false),
			mk("Photos", true),
			mk("photo.JPEG", false),
			mk("a.png", false),
			mk("Makefile", false),
			mk(".env", false),
			mk("report.pdf", false),
			mk("cover.jpg", false),
		},
		Sorting: Sorting{By: "kind", Asc: asc},
	}
}

func TestApplySortByKindAscending(t *testing.T) {
	l := kindListing(true)
	l.ApplySort()
	want := []string{"Photos", ".env", "Makefile", "cover.jpg", "photo.JPEG", "report.pdf", "a.png", "b.png"}
	got := names(l)
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("kind asc = %v, want %v", got, want)
		}
	}
}

func TestApplySortByKindDescendingIsReverse(t *testing.T) {
	asc, desc := kindListing(true), kindListing(false)
	asc.ApplySort()
	desc.ApplySort()
	a, d := names(asc), names(desc)
	for i := range a {
		if a[i] != d[len(d)-1-i] {
			t.Fatalf("kind desc = %v, want reverse of %v", d, a)
		}
	}
}

func TestKindKeyAliases(t *testing.T) {
	cases := map[string]string{"x.jpeg": "x.jpg", "x.YML": "x.yaml", "x.docx": "x.doc"}
	for a, b := range cases {
		if kindKey(&FileInfo{Name: a}) != kindKey(&FileInfo{Name: b}) {
			t.Errorf("%s and %s should share a kind", a, b)
		}
	}
	if kindKey(&FileInfo{Name: "dir", IsDir: true}) >= kindKey(&FileInfo{Name: "Makefile"}) {
		t.Error("folders must sort before extensionless files")
	}
}
