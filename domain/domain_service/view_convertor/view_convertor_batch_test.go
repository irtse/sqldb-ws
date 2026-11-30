package view_convertor

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	ds "sqldb-ws/domain/schema/database_resources"
	sm "sqldb-ws/domain/schema/models"
	"sqldb-ws/domain/utils"
	conn "sqldb-ws/infrastructure/connector/db"
)

// ---- minimal in-memory SQL driver: records queries, answers from a router ----

type fakeAnswer struct {
	cols []string
	rows [][]string
}

type fakeDriver struct {
	mu      sync.Mutex
	queries []string
	route   func(q string) fakeAnswer
}

func (f *fakeDriver) Open(string) (driver.Conn, error) { return &fakeConn{f}, nil }

type fakeConn struct{ f *fakeDriver }

func (c *fakeConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not supported") }
func (c *fakeConn) Close() error                        { return nil }
func (c *fakeConn) Begin() (driver.Tx, error)           { return nil, errors.New("not supported") }
func (c *fakeConn) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	c.f.mu.Lock()
	c.f.queries = append(c.f.queries, q)
	c.f.mu.Unlock()
	a := c.f.route(q)
	return &fakeRows{a: a}, nil
}

type fakeRows struct {
	a fakeAnswer
	i int
}

func (r *fakeRows) Columns() []string { return r.a.cols }
func (r *fakeRows) Close() error      { return nil }
func (r *fakeRows) Next(dest []driver.Value) error {
	if r.i >= len(r.a.rows) {
		return io.EOF
	}
	for j, v := range r.a.rows[r.i] {
		dest[j] = []byte(v)
	}
	r.i++
	return nil
}

var registerOnce sync.Once
var current *fakeDriver

type driverProxy struct{}

func (driverProxy) Open(n string) (driver.Conn, error) { return current.Open(n) }

// fakeDomain overrides only what preload uses.
type fakeDomain struct {
	utils.DomainITF
	db   *conn.Database
	user string
}

func (d *fakeDomain) GetDb() *conn.Database { return d.db }
func (d *fakeDomain) GetUserID() string     { return d.user }

func newFakeConvertor(t *testing.T, route func(string) fakeAnswer) (*ViewConvertor, *fakeDriver) {
	registerOnce.Do(func() { sql.Register("fakebatch", driverProxy{}) })
	current = &fakeDriver{route: route}
	sqldb, err := sql.Open("fakebatch", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqldb.Close() })
	return &ViewConvertor{Domain: &fakeDomain{db: &conn.Database{Driver: "postgres", Conn: sqldb}, user: "7"}}, current
}

var inRe = regexp.MustCompile(`IN \(([0-9,]+)\)`)

func inList(q string) []string {
	m := inRe.FindStringSubmatch(q)
	if m == nil {
		return nil
	}
	ids := strings.Split(m[1], ",")
	sort.Strings(ids)
	return ids
}

func TestPreloadBatchesPerTable(t *testing.T) {
	saved := sm.SchemaRegistry
	defer func() { sm.SchemaRegistry = saved }()
	author := sm.SchemaModel{ID: "20", Name: "author", Fields: []sm.FieldModel{{Name: "name", Type: "varchar"}}}
	article := sm.SchemaModel{ID: "21", Name: "article", Fields: []sm.FieldModel{
		{Name: "name", Type: "varchar"},
		{Name: "author_id", Type: "integer", Link: "20"},
		{Name: "co_author_id", Type: "integer", Link: "20"},
	}}
	sm.SchemaRegistry = map[string]sm.SchemaModel{"author": author, "article": article}

	v, f := newFakeConvertor(t, func(q string) fakeAnswer {
		switch {
		case strings.HasPrefix(q, "SELECT * FROM author"):
			return fakeAnswer{cols: []string{"id", "name"}, rows: [][]string{{"1", "Alice"}, {"2", "Bob"}}}
		case strings.Contains(q, "FROM "+ds.DBDataAccess.Name):
			return fakeAnswer{cols: []string{ds.DestTableDBField}, rows: [][]string{{"100"}}}
		case strings.Contains(q, "FROM "+ds.DBShare.Name):
			sh := "shared_" + ds.UserDBField
			return fakeAnswer{cols: []string{ds.DestTableDBField, ds.UserDBField, sh}, rows: [][]string{
				{"100", "7", "8"}, // I shared 100 to 8
				{"101", "9", "7"}, // 9 shared 101 to me
				{"100", "7", "8"}, // duplicate share: must not duplicate the name
			}}
		case strings.Contains(q, "FROM "+ds.DBUser.Name):
			return fakeAnswer{cols: []string{"id", "name"}, rows: [][]string{{"8", "Hugo"}, {"9", "Iris"}}}
		}
		return fakeAnswer{}
	})

	results := utils.Results{
		{"id": "100", "author_id": "1", "co_author_id": "2"},
		{"id": "101", "author_id": "1", "co_author_id": "3"}, // 3 does not exist
		{"id": "102", "author_id": "abc"},                    // not an int: not batched
	}
	b := v.preload(results, func(int) *sm.SchemaModel { return &article }, false)

	// one query per linked table + data access + share + users, whatever the row count.
	if len(f.queries) != 4 {
		t.Fatalf("expected 4 queries, got %d:\n%s", len(f.queries), strings.Join(f.queries, "\n"))
	}
	if got := inList(f.queries[0]); !reflect.DeepEqual(got, []string{"1", "2", "3"}) {
		t.Errorf("author ids = %v (%s)", got, f.queries[0])
	}
	if !strings.Contains(f.queries[0], "(active=true)") {
		t.Errorf("link query must keep the active filter: %s", f.queries[0])
	}

	if r, known := b.link("author", "1"); !known || utils.GetString(r, "name") != "Alice" {
		t.Errorf("author 1 = %v %v", r, known)
	}
	if r, known := b.link("author", "3"); !known || r != nil {
		t.Errorf("author 3 should be known as missing, got %v %v", r, known)
	}
	if _, known := b.link("author", "abc"); known {
		t.Errorf("non-int id must fall back to the per-row query")
	}

	if n, known := b.isNew("21", "100"); !known || n {
		t.Errorf("100 was read: isNew=%v known=%v", n, known)
	}
	if n, known := b.isNew("21", "101"); !known || !n {
		t.Errorf("101 never read: isNew=%v known=%v", n, known)
	}

	if u, ok := b.shared("21", "100", false); !ok || !reflect.DeepEqual(u, []string{"Hugo"}) {
		t.Errorf("shared to on 100 = %v %v", u, ok)
	}
	if u, ok := b.shared("21", "101", true); !ok || !reflect.DeepEqual(u, []string{"Iris"}) {
		t.Errorf("shared by on 101 = %v %v", u, ok)
	}
	if u, ok := b.shared("21", "102", false); !ok || len(u) != 0 || u == nil {
		t.Errorf("no share on 102 should give an empty list, got %#v %v", u, ok)
	}
}

func TestPreloadSkipsSingleRowAndNilBatch(t *testing.T) {
	v, f := newFakeConvertor(t, func(string) fakeAnswer { return fakeAnswer{} })
	sch := sm.SchemaModel{ID: "21", Name: "article"}
	b := v.preload(utils.Results{{"id": "1"}}, func(int) *sm.SchemaModel { return &sch }, false)
	if len(f.queries) != 0 {
		t.Errorf("single record should not preload, got %v", f.queries)
	}
	if _, known := b.link("x", "1"); known {
		t.Error("empty batch must not claim knowledge")
	}
	var nilBatch *pageBatch
	if _, known := nilBatch.isNew("21", "1"); known {
		t.Error("nil batch must not claim knowledge")
	}
}

func TestPreloadSharedSkippedForDestTableSchemas(t *testing.T) {
	v, f := newFakeConvertor(t, func(string) fakeAnswer { return fakeAnswer{} })
	task := sm.SchemaModel{ID: "30", Name: "task", Fields: []sm.FieldModel{
		{Name: ds.DestTableDBField, Type: "integer"}, {Name: ds.SchemaDBField, Type: "integer"}}}
	b := v.preload(utils.Results{{"id": "1"}, {"id": "2"}}, func(int) *sm.SchemaModel { return &task }, false)
	for _, q := range f.queries {
		if strings.Contains(q, ds.DBShare.Name) {
			t.Errorf("share must not be batched for dest_table schemas: %s", q)
		}
	}
	if _, ok := b.shared("30", "1", false); ok {
		t.Error("shared must fall back for dest_table schemas")
	}
}
