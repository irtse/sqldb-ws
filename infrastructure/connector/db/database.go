package connector

import (
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/lib/pq"
	"github.com/rs/zerolog"
)

/*
Generic Connector to DB
*/
const PostgresDriver = "postgres"
const MySQLDriver = "mysql"

var (
	log     zerolog.Logger
	drivers = []string{
		PostgresDriver,
		MySQLDriver,
	}
)

type Database struct {
	Driver         string
	Url            string
	SQLGroupBy     string
	SQLView        string
	SQLOrder       string
	SQLDir         string
	SQLLimit       string
	SQLRestriction string
	SQLUnionAll    []string
	LogQueries     bool
	Conn           *sql.DB
}

func (d *Database) GetDriver() string {
	if d == nil || d.Conn == nil {
		d = Open(d)
		defer d.Close()
	}
	return d.Driver
}

func (d *Database) GetConn() *sql.DB {
	if d == nil || d.Conn == nil {
		d = Open(d)
		defer d.Close()
	}
	return d.Conn
}

func (d *Database) GetSQLView() string {
	if d == nil || d.Conn == nil {
		d = Open(d)
		defer d.Close()
	}
	return d.SQLView
}

func (d *Database) GetSQLOrder() string {
	if d == nil || d.Conn == nil {
		d = Open(d)
		defer d.Close()
	}
	return d.SQLOrder
}

func (d *Database) GetSQLGroupBy() string {
	if d == nil || d.Conn == nil {
		d = Open(d)
		defer d.Close()
	}
	return d.SQLGroupBy
}

func (d *Database) GetSQLDir() string {
	if d == nil || d.Conn == nil {
		d = Open(d)
		defer d.Close()
	}
	return d.SQLDir
}

func (d *Database) GetSQLLimit() string {
	if d == nil || d.Conn == nil {
		d = Open(d)
		defer d.Close()
	}
	return d.SQLLimit
}

func (d *Database) GetSQLRestriction() string {
	if d == nil || d.Conn == nil {
		d = Open(d)
		defer d.Close()
	}
	return d.SQLRestriction
}

func (d *Database) GetSQLUnionAll() []string {
	if d == nil || d.Conn == nil {
		d = Open(d)
		defer d.Close()
	}
	return d.SQLUnionAll
}

func (d *Database) SetSQLUnionAll(unions []string) {
	if d == nil || d.Conn == nil {
		d = Open(d)
		defer d.Close()
	}
	d.SQLUnionAll = unions
}

func (d *Database) SetSQLView(s string) {
	if d == nil || d.Conn == nil {
		d = Open(d)
		defer d.Close()
	}
	d.SQLView = s
}

func (d *Database) SetSQLOrder(s string) {
	if d == nil || d.Conn == nil {
		d = Open(d)
		defer d.Close()
	}
	d.SQLOrder = s
}

func (d *Database) SetSQLGroupBy(s string) {
	if d == nil || d.Conn == nil {
		d = Open(d)
		defer d.Close()
	}
	d.SQLGroupBy = s
}

func (d *Database) SetSQLLimit(s string) {
	if d == nil || d.Conn == nil {
		d = Open(d)
		defer d.Close()
	}
	d.SQLLimit = s
}

func (d *Database) SetSQLRestriction(s string) {
	if d == nil || d.Conn == nil {
		d = Open(d)
		defer d.Close()
	}
	d.SQLRestriction = s
}

var (
	sharedMu   sync.Mutex
	sharedConn *sql.DB
)

// envInt reads a positive integer from the environment, falling back to def.
func envInt(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil && v > 0 {
		return v
	}
	return def
}

func sharedPool(driver string, url string) (*sql.DB, error) {
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if sharedConn != nil {
		return sharedConn, nil
	}
	conn, err := sql.Open(driver, url)
	if err != nil {
		return nil, err
	}
	conn.SetMaxOpenConns(envInt("DB_MAX_OPEN_CONNS", 25))
	conn.SetMaxIdleConns(envInt("DB_MAX_IDLE_CONNS", 10))
	conn.SetConnMaxLifetime(time.Duration(envInt("DB_CONN_MAX_LIFETIME_MIN", 30)) * time.Minute)
	conn.SetConnMaxIdleTime(time.Duration(envInt("DB_CONN_MAX_IDLE_MIN", 5)) * time.Minute)
	sharedConn = conn
	return sharedConn, nil
}

func Open(beforeDB *Database) *Database {
	if beforeDB != nil && beforeDB.Conn != nil {
		return beforeDB
	}
	db := &Database{Driver: os.Getenv("DBDRIVER")}
	if !slices.Contains(drivers, db.Driver) {
		log.Error().Msg("Invalid DB driver!")
		return nil
	}

	db.Url = fmt.Sprintf(
		"host=%s port=%s user=%s password=%s dbname=%s sslmode=%s",
		os.Getenv("DBHOST"),
		os.Getenv("DBPORT"),
		os.Getenv("DBUSER"),
		os.Getenv("DBPWD"),
		os.Getenv("DBNAME"),
		os.Getenv("DBSSL"),
	)

	var err error
	db.Conn, err = sharedPool(db.Driver, db.Url)
	if err != nil {
		log.Error().Msgf("Error opening database: %v", err)
		return nil
	}
	return db
}

// Close releases the Database. The shared pool is never closed here: its
// connections are returned to the pool automatically after each query.
// A connection that is not the shared pool (e.g. injected in tests) is closed.
func (db *Database) Close() {
	if db == nil || db.Conn == nil {
		return
	}
	sharedMu.Lock()
	shared := db.Conn == sharedConn
	sharedMu.Unlock()
	if !shared {
		db.Conn.Close()
		db.Conn = nil
	}
}

// Clone returns a copy of the Database with its own query-filter state,
// sharing the same connection pool. Use it to query from another goroutine.
func (db *Database) Clone() *Database {
	if db == nil {
		return Open(nil)
	}
	cp := *db
	cp.SQLUnionAll = append([]string{}, db.SQLUnionAll...)
	return &cp
}

func (db *Database) ClearQueryFilter() *Database {
	if db == nil || db.Conn == nil {
		db = Open(db)
		defer db.Close()
	}
	db.SQLOrder = ""
	db.SQLRestriction = ""
	db.SQLView = ""
	db.SQLLimit = ""
	db.SQLDir = ""
	db.SQLUnionAll = []string{}
	return db
}

type DB interface {
	GetConn() *sql.DB
	GetSQLView() string
	GetSQLGroupBy() string
	GetSQLOrder() string
	GetSQLDir() string
	GetSQLLimit() string
	GetSQLRestriction() string
	GetSQLUnionAll() []string
	SetSQLUnionAll(s []string)
	SetSQLView(s string)
	SetSQLOrder(s string)
	SetSQLLimit(s string)
	SetSQLGroupBy(s string)
	SetSQLRestriction(s string)
	Close()
	ClearQueryFilter() *Database
	DeleteQueryWithRestriction(name string, restrictions map[string]interface{}, isOr bool) error
	SelectQueryWithRestriction(name string, restrictions interface{}, isOr bool) ([]map[string]interface{}, error)
	SimpleMathQuery(algo string, name string, restrictions interface{}, isOr bool) ([]map[string]interface{}, error)
	MathQuery(algo string, name string, naming ...string) ([]map[string]interface{}, error)
	SchemaQuery(name string) ([]map[string]interface{}, error)
	ListTableQuery() ([]map[string]interface{}, error)
	CreateTableQuery(name string) error
	UpdateQuery(name string, record map[string]interface{}, restriction map[string]interface{}, isOr bool) error
	DeleteQuery(name string, colName string) error
	BuildDeleteQueryWithRestriction(name string, restrictions map[string]interface{}, isOr bool) string
	BuildSimpleMathQueryWithRestriction(algo string, name string, restrictions interface{}, isOr bool, restr ...string) string
	BuildSelectQueryWithRestriction(name string, restrictions interface{}, isOr bool, view ...string) string
	BuildMathQuery(algo string, name string, naming ...string) string
	BuildDeleteQuery(tableName string, colName string) string
	BuildDropTableQueries(name string) []string
	BuildSchemaQuery(name string) string
	BuildListTableQuery() string
	CreateQuery(name string, record map[string]interface{}, verify func(string) (string, bool)) (int64, error)
	BuildCreateTableQuery(name string) string
	BuildCreateQueries(tableName string, values string, cols string, typ string) []string
	ApplyQueryFilters(restr string, order string, limit string, views string, additionnalRestriction ...string)
	BuildUpdateQuery(tableName string, col string, value interface{}, set string, cols []string, colValues []string, ok bool, verify func(string) (string, bool)) (string, []string, []string)
	BuildUpdateQueryWithRestriction(tableName string, record map[string]interface{}, restrictions map[string]interface{}, isOr bool) (string, error)
	BuildUpdateRowQuery(tableName string, record map[string]interface{}, verify func(string) (string, bool)) (string, error)
	BuildUpdateColumnQueries(tableName string, record map[string]interface{}, verify func(string) (string, bool)) ([]string, error)
	Prepare(query string) (*sql.Stmt, error)
	RowResultToMap(rows *sql.Rows, columnNames []string, columnType map[string]string) (map[string]interface{}, error)
	GetDriver() string
	Query(query string) error
	QueryRow(query string) (int64, error)
}
