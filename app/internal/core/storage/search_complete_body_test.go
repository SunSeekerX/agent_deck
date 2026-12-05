package storage

import (
	"fmt"
	"strings"
	"testing"
)

func TestCompleteBodySearchPreservesMetadataUpdates(t *testing.T) {
	s, err := OpenSearchEngine("", ":memory:", false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	d := SearchDoc{Key: "full", DocType: "session", AgentID: "codex", EnvID: "windows", Title: "TitleOnlyWord", Body: "BodyOnlyWord 深夜排障记录"}
	if err := s.UpsertDoc(d); err != nil {
		t.Fatal(err)
	}
	d.Body = ""
	d.Title = "ChangedTitleOnlyWord"
	d.PreserveBody = true
	if err := s.UpsertDoc(d); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"BodyOnlyWord", "排障", "ChangedTitleOnlyWord BodyOnlyWord"} {
		hits, err := s.Search(HybridQuery{Text: query})
		if err != nil || len(hits) != 1 || hits[0].Key != d.Key {
			t.Fatalf("preserved body query %q failed: %+v %v", query, hits, err)
		}
	}
	d.PreserveBody = false
	if err := s.UpsertDoc(d); err != nil {
		t.Fatal(err)
	}
	hits, err := s.Search(HybridQuery{Text: "BodyOnlyWord"})
	if err != nil || len(hits) != 0 {
		t.Fatalf("explicit body clear retained old text: %+v %v", hits, err)
	}
}

func TestCompleteBodySearchHasNoTextOrUniqueTermCutoff(t *testing.T) {
	s, err := OpenSearchEngine("", ":memory:", false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var middle strings.Builder
	for i := 0; i < 10000; i++ {
		fmt.Fprintf(&middle, "keyword%05d ", i)
		if i == 4500 {
			middle.WriteString("氧氪 MIDDLE_ONLY_PHRASE_66221 ")
		}
	}
	body := strings.Repeat("a", 3*1024*1024) + " " + middle.String() + " " + strings.Repeat("b", 6*1024*1024)
	if err := s.UpsertDoc(SearchDoc{Key: "long", DocType: "session", Body: body}); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"MIDDLE_ONLY_PHRASE_66221", "ONLY_PHRASE", "氧氪", "keyword04500 keyword09999"} {
		hits, err := s.Search(HybridQuery{Text: query})
		if err != nil || len(hits) != 1 || hits[0].Key != "long" {
			t.Fatalf("complete body query %q failed: %+v %v", query, hits, err)
		}
	}
	if err := s.DeleteDoc("long"); err != nil {
		t.Fatal(err)
	}
	hits, err := s.Search(HybridQuery{Text: "MIDDLE_ONLY_PHRASE_66221"})
	if err != nil || len(hits) != 0 {
		t.Fatalf("deleted body remains searchable: %+v %v", hits, err)
	}
}

func TestCompleteBodySearchFailureRollsBackBodyReplacement(t *testing.T) {
	s, err := OpenSearchEngine("", ":memory:", false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	d := SearchDoc{Key: "failure", Body: "OriginalBody9981"}
	if err := s.UpsertDoc(d); err != nil {
		t.Fatal(err)
	}
	// 在真实搜索数据库上制造写失败，验证正文删除和替换属于同一事务。
	if _, err := s.ftsDB.Exec(`PRAGMA query_only=ON`); err != nil {
		t.Fatal(err)
	}
	d.Body = "ReplacementBody7762"
	if err := s.UpsertDoc(d); err == nil {
		t.Fatal("read-only search database unexpectedly accepted replacement")
	}
	if _, err := s.ftsDB.Exec(`PRAGMA query_only=OFF`); err != nil {
		t.Fatal(err)
	}
	hits, err := s.Search(HybridQuery{Text: "OriginalBody9981"})
	if err != nil || len(hits) != 1 {
		t.Fatalf("failed replacement destroyed original body: %+v %v", hits, err)
	}
	if err := s.UpsertDoc(d); err != nil {
		t.Fatal(err)
	}
	hits, err = s.Search(HybridQuery{Text: "ReplacementBody7762"})
	if err != nil || len(hits) != 1 {
		t.Fatalf("retry did not replace body: %+v %v", hits, err)
	}
}
