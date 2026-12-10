package diff

import (
	"testing"
)

func TestParseHunks(t *testing.T) {
	patch := "@@ -10,4 +10,5 @@ func main() {\n" +
		" \tctx := context.Background()\n" +
		"-\told()\n" +
		"+\tnew1()\n" +
		"+\tnew2()\n" +
		" \tdone()\n" +
		"\n" + // empty context line with its leading space stripped
		"@@ -40 +41 @@\n" +
		"-x\n" +
		"\\ No newline at end of file\n" +
		"+y\n"
	hunks, err := ParseHunks(patch)
	if err != nil {
		t.Fatal(err)
	}
	if len(hunks) != 2 {
		t.Fatalf("got %d hunks", len(hunks))
	}
	h := hunks[0]
	if h.OldStart != 10 || h.OldLines != 4 || h.NewStart != 10 || h.NewLines != 5 || h.Section != "func main() {" {
		t.Errorf("header = %+v", h)
	}
	want := []Line{
		{Kind: Context, Old: 10, New: 10, Text: "\tctx := context.Background()"},
		{Kind: Del, Old: 11, Text: "\told()"},
		{Kind: Add, New: 11, Text: "\tnew1()"},
		{Kind: Add, New: 12, Text: "\tnew2()"},
		{Kind: Context, Old: 12, New: 13, Text: "\tdone()"},
		{Kind: Context, Old: 13, New: 14, Text: ""},
	}
	if len(h.Lines) != len(want) {
		t.Fatalf("lines = %+v", h.Lines)
	}
	for i := range want {
		if h.Lines[i] != want[i] {
			t.Errorf("[%d] = %+v, want %+v", i, h.Lines[i], want[i])
		}
	}
	h2 := hunks[1]
	if h2.OldStart != 40 || h2.OldLines != 1 || !h2.Lines[0].NoNewline || h2.Lines[1].New != 41 {
		t.Errorf("hunk 2 = %+v", h2)
	}
}

func TestParseHunksBadHeader(t *testing.T) {
	if _, err := ParseHunks("@@ -x +1 @@\n+a"); err == nil {
		t.Error("want error")
	}
}

func TestParseGitDiff(t *testing.T) {
	text := `diff --git a/main.go b/main.go
index 111..222 100644
--- a/main.go
+++ b/main.go
@@ -1,2 +1,2 @@
 package main
-var x = 1
+var x = 2
diff --git a/new.txt b/new.txt
new file mode 100644
index 000..333
--- /dev/null
+++ b/new.txt
@@ -0,0 +1 @@
+hello
diff --git a/gone.txt b/gone.txt
deleted file mode 100644
--- a/gone.txt
+++ /dev/null
@@ -1 +0,0 @@
-bye
diff --git a/old name.go b/new name.go
similarity index 90%
rename from old name.go
rename to new name.go
diff --git a/logo.png b/logo.png
Binary files a/logo.png and b/logo.png differ
`
	files, err := ParseGitDiff(text)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 5 {
		t.Fatalf("got %d files", len(files))
	}
	checks := []struct {
		path   string
		status Status
		add    int
		del    int
	}{
		{"main.go", Modified, 1, 1},
		{"new.txt", Added, 1, 0},
		{"gone.txt", Deleted, 0, 1},
		{"new name.go", Renamed, 0, 0},
		{"logo.png", Modified, 0, 0},
	}
	for i, c := range checks {
		f := files[i]
		if f.Path() != c.path || f.Status != c.status || f.Additions != c.add || f.Deletions != c.del {
			t.Errorf("[%d] = %s %s +%d -%d, want %+v", i, f.Path(), f.Status, f.Additions, f.Deletions, c)
		}
	}
	if files[3].OldPath != "old name.go" {
		t.Errorf("rename old path = %q", files[3].OldPath)
	}
	if !files[4].Binary {
		t.Error("logo.png should be binary")
	}
	if files[2].OldPath != "gone.txt" || files[1].OldPath != "new.txt" && files[1].OldPath != "" {
		t.Errorf("paths: %+v %+v", files[1], files[2])
	}
}

func TestParseGitDiffEmpty(t *testing.T) {
	files, err := ParseGitDiff("")
	if err != nil || len(files) != 0 {
		t.Fatalf("got %v %v", files, err)
	}
}
