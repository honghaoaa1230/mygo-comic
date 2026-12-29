package model

import "testing"

func TestClassifyFileAndMime_JFIF(t *testing.T) {
	cases := []struct {
		name     string
		isDir    bool
		wantKind EntryKind
		wantMIME string
	}{
		{name: "01.jfif", wantKind: KindImage, wantMIME: "image/jpeg"},
		{name: "COVER.JFIF", wantKind: KindImage, wantMIME: "image/jpeg"},
		{name: "/comics/ch1/02.JfIf", wantKind: KindImage, wantMIME: "image/jpeg"},
		{name: "01.jpg", wantKind: KindImage, wantMIME: "image/jpeg"},
		{name: "01.jpeg", wantKind: KindImage, wantMIME: "image/jpeg"},
		{name: "folder.jfif", isDir: true, wantKind: KindDir, wantMIME: "image/jpeg"},
	}

	for _, tc := range cases {
		if got := ClassifyFile(tc.name, tc.isDir); got != tc.wantKind {
			t.Errorf("ClassifyFile(%q, %v) = %q, want %q", tc.name, tc.isDir, got, tc.wantKind)
		}
		if got := MimeByFilename(tc.name); got != tc.wantMIME {
			t.Errorf("MimeByFilename(%q) = %q, want %q", tc.name, got, tc.wantMIME)
		}
	}
}
