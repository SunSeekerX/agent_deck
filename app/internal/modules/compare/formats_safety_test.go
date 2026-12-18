package compare

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHexFullFileAndResync(t *testing.T) {
	t.Parallel()
	left := make([]byte, 9<<20)
	right := make([]byte, len(left))
	left[len(left)-1] = 99
	result := CompareHex(left, right, DefaultHexRuleConfig())
	if result.Stats.DiffBytes != 1 || len(result.DiffRowIdxs) != 1 || result.LeftChecksum.Size != int64(len(left)) {
		t.Fatal(result.Stats)
	}
	out := CopyHexRowLeftToRight(left, right, result.RowAt(result.DiffRowIdxs[0]))
	if !bytes.Equal(out, left) {
		t.Fatal("large tail lost")
	}
	fn := filepath.Join(t.TempDir(), "out.bin")
	if err := WriteEndpoint(t.Context(), ParseEndpoint(fn), VFSOpenOptions{}, bytes.NewReader(out)); err != nil {
		t.Fatal(err)
	}
	if written, err := os.ReadFile(fn); err != nil || !bytes.Equal(written, left) {
		t.Fatal("truncated save", err)
	}
	rules := DefaultHexRuleConfig()
	rules.AlignMode = HexAlignResync
	a, b := []byte("ab-cdefghijkl"), []byte("abcdefghijkl")
	row := CompareHex(a, b, rules).RowAt(0)
	if !bytes.Equal(CopyHexRowLeftToRight(a, b, row), a) || !bytes.Equal(CopyHexRowRightToLeft(a, b, row), b) {
		t.Fatal("resync copy misplaced bytes")
	}
}

func TestLineMappingAndMergeBoundaries(t *testing.T) {
	t.Parallel()
	r := DefaultTextRuleConfig()
	if len(DiffText("abc", "abc\n", r).Hunks) != 1 {
		t.Fatal("trailing newline hidden")
	}
	if got := MergeText3Way("A\nb", "a\nb", "a\nB", r); got.ConflictCount != 0 || got.BuildOutput() != "A\nB" {
		t.Fatalf("adjacent edits %q", got.BuildOutput())
	}
	if got := MergeText3Way("a\nx\nb", "a\nb", "a\nB", r); got.BuildOutput() != "a\nx\nB" {
		t.Fatalf("insertion %q", got.BuildOutput())
	}
	a, b := "x\na\nq\nb", "a\nb"
	for _, row := range DiffText(a, b, r).Rows {
		if row.LeftText == "q" && CopySingleRowLeftToRight(a, b, row) != "a\nq\nb" {
			t.Fatal("wrong insert position")
		}
	}
	r.SortLines = true
	a = "z\na"
	b = "z\nb"
	sorted := DiffText(a, b, r)
	if got := CopyHunkLeftToRight(a, b, sorted.Hunks[0]); got != a {
		t.Fatal("wrong sorted copy", got)
	}
	r = DefaultTextRuleConfig()
	r.IgnoreComments = true
	if DiffTextForFile("x.go", "x := \"https://A\"", "x := \"https://B\"", r).Stats.ImportantDiffs != 1 {
		t.Fatal("URL treated as comment")
	}
	if DiffTextForFile("x.go", "/*\nx\n*/", "/*\ny\n*/", r).Stats.ImportantDiffs != 0 {
		t.Fatal("multiline comment")
	}
	r.CustomFormats = []FileFormatSpec{{Masks: []string{"*.custom"}, LineComment: "#"}}
	if DiffTextForFile("file.custom", "a#1", "a#2", r).Stats.ImportantDiffs != 0 {
		t.Fatal("custom format")
	}
	p := GenerateUnifiedPatch("a", "b", "-- before\n", "++ after\n", 1)
	files := ParseUnifiedPatch(p)
	if len(files) != 1 || files[0].Added != 1 || files[0].Deleted != 1 || files[0].NewPath != "b" {
		t.Fatalf("patch content mistaken for header: %+v", files)
	}
	if !strings.Contains(GenerateUnifiedPatch("a", "b", "abc", "abc\n", 1), "No newline") {
		t.Fatal("EOF patch")
	}
}

func TestEncodingAndTablePreservation(t *testing.T) {
	t.Parallel()
	for _, enc := range []string{"utf-16le-no-bom", "utf-16be-no-bom", "utf-16le", "utf-8-bom"} {
		input := "abc\r\nxyz"
		b, err := EncodeTextChecked(input, enc)
		if err != nil {
			t.Fatal(err)
		}
		text, got := DecodeTextWithEncoding(b, "auto")
		if text != input || got != enc {
			t.Fatal(enc, got)
		}
	}
	if _, err := EncodeTextChecked("🌱", "latin1"); err == nil {
		t.Fatal("lossy encoding accepted")
	}
	for _, name := range []string{"x.docx", "a.pdf", "a.xlsx"} {
		if IsTextWritable(name, "utf-8") {
			t.Fatal(name)
		}
	}
	cfg := DefaultTableRuleConfig()
	l, _ := LoadTableDataset("a.csv", []byte("ID,A,B\n1,a,b\n"), cfg, "")
	r, _ := LoadTableDataset("b.csv", []byte("B,A,ID,C\nb,old,1,c\ny,x,2,d\n"), cfg, "")
	cmp := CompareTables(l, r, cfg)
	for _, row := range cmp.Rows {
		CopyTableRowToRight(&r, row)
	}
	if strings.Join(r.Rows[0], ",") != "b,a,1,c" || strings.Join(r.Rows[1], ",") != "y,x,2,d" {
		t.Fatal(r.Rows)
	}
	for _, format := range []string{"json", "xlsx"} {
		if (TableDataset{Format: format}).CanWriteOriginal("book." + format) {
			t.Fatal("would overwrite " + format)
		}
	}
}

func TestPictureAlignmentAndTypedRegistryPatch(t *testing.T) {
	t.Parallel()
	img := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	if dx, dy := AutoAlignPictureOffset(img, img, 8); dx != 0 || dy != 0 {
		t.Fatal(dx, dy)
	}
	cfg := DefaultPictureRuleConfig()
	cfg.OffsetX = -1
	cfg.OffsetY = -1
	result := ComparePictures(img, img, "png", "png", cfg)
	if result.Stats.TotalPixels != 23 || result.Stats.DiffPixels != 14 || !ProbePicturePixel(result, 0, 0, cfg).HasRight {
		t.Fatal(result.Stats)
	}
	prefix := "[HKCU\\Software\\AgentDeckTest]\n"
	regL := ParseRegFileBytes("a", []byte(prefix+"\"Empty\"=\"was set\"\n\"Gone\"=\"yes\"\n"))
	regR := ParseRegFileBytes("b", []byte(prefix+"\"Empty\"=\"\"\n\"Bin\"=hex:ab,cd\n\"Multi\"=hex(7):61,00,00,00,00,00\n\"Num\"=hex(b):01,00,00,00,00,00,00,00\n"))
	patch := ExportRegistryDiffReg(CompareRegistry(regL, regR), true)
	for _, want := range []string{"\"Empty\"=\"\"", "\"Gone\"=-", "hex:ab,cd", "hex(b):", "hex(7):"} {
		if !strings.Contains(patch, want) {
			t.Fatal(want, patch)
		}
	}
}

func TestMP3FieldUpdateRetainsOtherFrames(t *testing.T) {
	t.Parallel()
	payload := []byte{255, 251, 144, 0, 1, 2, 3, 4}
	tags := WriteMP3ID3v23(payload, AudioMeta{Title: "before", Track: "3", AlbumArtist: "band", Comment: "note"})
	apic := []byte("APIC000000artwork")
	binary.BigEndian.PutUint32(apic[4:8], 7)
	apic[8] = 0
	apic[9] = 0
	input := append(append(append([]byte{}, tags[:10]...), apic...), tags[10:]...)
	encodeSynchsafe(input[6:], len(input)-len(payload)-10)
	out, err := UpdateMP3Tags(input, AudioMeta{Track: "8"}, "Track")
	if err != nil {
		t.Fatal(err)
	}
	got := ParseAudioMetaBytes("sample.mp3", out)
	if got.Title != "before" || got.Track != "8" || got.Comment != "note" || got.AlbumArtist != "band" || !bytes.Contains(out, apic) || !bytes.HasSuffix(out, payload) {
		t.Fatalf("lost metadata %+v", got)
	}
	if _, err := UpdateMP3Tags([]byte("fLaC"), AudioMeta{}, ""); err == nil {
		t.Fatal("non-MP3 modified")
	}
}

func TestReportsAndArchiveMembers(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	zip := filepath.Join(dir, "a.zip")
	if err := createTestZip(zip, map[string]string{"folder/file.txt": "content"}); err != nil {
		t.Fatal(err)
	}
	b, err := ReadEndpoint(t.Context(), ParseEndpoint(JoinEndpoint(zip, "folder/file.txt")), VFSOpenOptions{})
	if err != nil || string(b) != "content" {
		t.Fatal(err, string(b))
	}
	crit := DefaultFolderCriteria()
	crit.ExpandArchives = true
	res, err := CompareFolders(t.Context(), NewLocalVFS(dir), nil, crit, FilterConfig{})
	if err != nil || res.Stats.TotalFiles != 1 || res.Flat[len(res.Flat)-1].RelPath != "a.zip/folder/file.txt" {
		t.Fatal(err, res)
	}
	l, r := "same\none", "same\ntwo"
	txt := GenerateTextReport(DiffText(l, r, DefaultTextRuleConfig()), l, r, ReportOptions{Format: ReportJSON, OnlyDiffs: true})
	if !json.Valid([]byte(txt)) || strings.Contains(txt, "\"leftText\": \"same\"") {
		t.Fatal(txt)
	}
	raw := make([]byte, 40000)
	other := make([]byte, len(raw))
	other[len(raw)-1] = 99
	csv := GenerateHexReport(CompareHex(raw, other, DefaultHexRuleConfig()), ReportOptions{Format: ReportCSV, OnlyDiffs: true})
	if !strings.Contains(csv, "63") || strings.Contains(csv, "<html>") {
		t.Fatal("late differences absent")
	}
}

func TestGitConflictBoundariesAndMissingBase(t *testing.T) {
	t.Parallel()
	data := "intro\r\n<<<<<<< HEAD\r\n=======\r\nnew\r\n>>>>>>> other\r\n<<<<<<< left\r\nA\r\n||||||| base\r\nB\r\n=======\r\nC\r\n>>>>>>> right\r\nend"
	l, b, r, merge := ParseGitConflictMerge(data)
	if merge == nil || merge.UnresolvedConflicts() != 2 || l != "intro\r\nA\r\nend" || b != "intro\r\nB\r\nend" || r != "intro\r\nnew\r\nC\r\nend" {
		t.Fatalf("%q %q %q %+v", l, b, r, merge)
	}
	if strings.Count(merge.BuildOutput(), "<<<<<<< LEFT") != 2 {
		t.Fatal("lost empty-side conflict")
	}
	merge.ResolveChunk(1, ChoiceRight, "")
	merge.ResolveChunk(2, ChoiceBase, "")
	if got := merge.BuildOutput(); got != "intro\r\nnew\r\nB\r\nend" {
		t.Fatalf("resolved %q", got)
	}
	for _, bad := range []string{"<<<<<<< HEAD\nmissing", "<<<<<<< HEAD\nnested\n<<<<<<< x\n=======\n>>>>>>> y\n", ">>>>>>> extra\n"} {
		if _, _, _, ok := ParseGitConflictFile(bad); ok {
			t.Fatalf("accepted incomplete input %q", bad)
		}
	}
}
