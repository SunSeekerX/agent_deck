package sshcore

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

type importTestConnector struct {
	driver       driver.Driver
	dsn          string
	armed        atomic.Bool
	cancel       context.CancelFunc
	failQuery    string
	failErr      error
	rollbackDone chan struct{}
}

func (c *importTestConnector) Driver() driver.Driver { return c.driver }
func (c *importTestConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	conn, err := c.driver.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &importTestConn{Conn: conn, connector: c}, nil
}

type importTestConn struct {
	driver.Conn
	connector *importTestConnector
}

func (c *importTestConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
	if err != nil || c.connector.rollbackDone == nil {
		return tx, err
	}
	return &importTestTx{Tx: tx, done: c.connector.rollbackDone}, nil
}

type importTestTx struct {
	driver.Tx
	done chan struct{}
}

func (tx *importTestTx) Rollback() error {
	err := tx.Tx.Rollback()
	close(tx.done)
	return err
}
func (c *importTestConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}
func (c *importTestConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if c.connector.failQuery != "" && strings.Contains(query, c.connector.failQuery) {
		return nil, c.connector.failErr
	}
	result, err := c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
	if err == nil && strings.Contains(query, "INSERT INTO ssh_hosts(") && c.connector.armed.CompareAndSwap(true, false) {
		c.connector.cancel()
	}
	return result, err
}

func TestImportMetadataWriteFailureIsReportedWithoutRawInputInLogErrors(t *testing.T) {
	t.Parallel()
	dsn := filepath.Join(t.TempDir(), "metadata.db")
	base, err := sql.Open("turso", dsn)
	if err != nil {
		t.Fatal(err)
	}
	injected := errors.New("simulated metadata write failure")
	connector := &importTestConnector{driver: base.Driver(), dsn: dsn, failQuery: "INSERT INTO ssh_snippets", failErr: injected}
	_ = base.Close()
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	defer db.Close()
	store, err := AttachDB(db)
	if err != nil {
		t.Fatal(err)
	}
	const rawLabel = "private input label with positional credential"
	res, err := ApplyImportPreview(store, ImportPreview{Snippets: []QuickSnippet{{Name: rawLabel, Command: "echo hello"}}}, DuplicateSkip)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.CommitWarnings) != 1 || len(res.CommitErrors) != 1 || res.SnippetsImported != 0 {
		t.Fatalf("metadata failure was lost: %+v", res)
	}
	if !strings.Contains(res.CommitWarnings[0], rawLabel) {
		t.Fatal("local result must identify failed item")
	}
	if !errors.Is(res.CommitErrors[0], injected) || strings.Contains(res.CommitErrors[0].Error(), rawLabel) {
		t.Fatal("log error must exclude the input label")
	}
}

func TestImportCancellationRollsBackHostBatchAndPreservesCompletedFolders(t *testing.T) {
	t.Parallel()
	dsn := filepath.Join(t.TempDir(), "import.db")
	base, err := sql.Open("turso", dsn)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	connector := &importTestConnector{driver: base.Driver(), dsn: dsn, cancel: cancel, rollbackDone: make(chan struct{})}
	_ = base.Close()
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	defer db.Close()
	store, err := AttachDB(db)
	if err != nil {
		t.Fatal(err)
	}
	original, err := store.SaveHost(HostProfile{Name: "original", Host: "192.0.2.1", Notes: "preserve"})
	if err != nil {
		t.Fatal(err)
	}
	connector.armed.Store(true)
	res, err := ApplyImportPreviewContext(ctx, store, ImportPreview{
		Folders: []string{"completed_folder"},
		Items: []ParsedHostItem{
			{Profile: HostProfile{Name: "original", Host: "192.0.2.1", Notes: "uncommitted"}},
			{Profile: HostProfile{Name: "new_host", Host: "192.0.2.2"}},
		},
	}, DuplicateOverwrite)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	select {
	case <-connector.rollbackDone:
	default:
		t.Fatal("import returned before native transaction rollback completed")
	}
	if res.HostsImported != 0 || res.HostsUpdated != 0 {
		t.Fatalf("rolled back rows reported committed: %+v", res)
	}
	hosts, err := store.ListHostsMeta()
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 1 || hosts[0].ID != original.ID || hosts[0].Notes != "preserve" {
		t.Fatalf("host transaction did not roll back: %+v", hosts)
	}
	folders, err := store.ListFoldersMeta()
	if err != nil || len(folders) != 1 || folders[0].Name != "completed_folder" {
		t.Fatalf("completed folder missing: folders=%+v err=%v", folders, err)
	}
}

func TestImportCanceledBeforeStartWritesNothing(t *testing.T) {
	t.Parallel()
	store, err := OpenStore(filepath.Join(t.TempDir(), "cancelled.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = ApplyImportPreviewContext(ctx, store, ImportPreview{Folders: []string{"must_not_exist"}}, DuplicateSkip)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation: %v", err)
	}
	folders, err := store.ListFoldersMeta()
	if err != nil || len(folders) != 0 {
		t.Fatalf("canceled import changed folders: %+v err=%v", folders, err)
	}
}

func TestImportBatchSortOrderIncludesExistingMaximumAfterExplicitOrder(t *testing.T) {
	t.Parallel()
	store, err := OpenStore(filepath.Join(t.TempDir(), "order.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.SaveHost(HostProfile{Name: "existing", Host: "192.0.2.1", SortOrder: 100}); err != nil {
		t.Fatal(err)
	}
	got, errs := store.saveHostsBatchTx([]batchHostWrite{
		{Profile: HostProfile{Name: "explicit", Host: "192.0.2.2", SortOrder: 5}, IsNew: true},
		{Profile: HostProfile{Name: "automatic", Host: "192.0.2.3"}, IsNew: true},
	})
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got[1].SortOrder <= 100 {
		t.Fatalf("automatic order ignored existing maximum: %d", got[1].SortOrder)
	}
}
