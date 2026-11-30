package connector

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	slowQueryOnce sync.Once
	slowQueryMin  time.Duration
)

// slowQueryThreshold reads DB_SLOW_QUERY_MS once; 0 (default) disables the log.
func slowQueryThreshold() time.Duration {
	slowQueryOnce.Do(func() {
		if ms, err := strconv.Atoi(os.Getenv("DB_SLOW_QUERY_MS")); err == nil && ms > 0 {
			slowQueryMin = time.Duration(ms) * time.Millisecond
		}
	})
	return slowQueryMin
}

func (db *Database) DeleteQueryWithRestriction(name string, restrictions map[string]interface{}, isOr bool) error {
	if db == nil || db.Conn == nil {
		db = Open(db)
		defer db.Close()
	}
	q := db.BuildDeleteQueryWithRestriction(name, restrictions, isOr)
	if strings.Contains(q, "main.") {
		name = name + " as main "
		q = db.BuildDeleteQueryWithRestriction(name, restrictions, isOr)
	}
	_, err := db.Conn.Exec(q)
	if err != nil {
		return nil
	}
	return err
}

func (db *Database) SelectQueryWithRestriction(name string, restrictions interface{}, isOr bool) ([]map[string]interface{}, error) {
	if db == nil || db.Conn == nil {
		db = Open(db)
		defer db.Close()
	}
	q := db.BuildSelectQueryWithRestriction(name, restrictions, isOr)
	if strings.Contains(q, "main.") {
		name = name + " as main "
		q = db.BuildSelectQueryWithRestriction(name, restrictions, isOr)
	}
	return db.QueryAssociativeArray(q)
}

func (db *Database) SimpleMathQuery(algo string, name string, restrictions interface{}, isOr bool) ([]map[string]interface{}, error) {
	if db == nil || db.Conn == nil {
		db = Open(db)
		defer db.Close()
	}
	q := db.BuildSimpleMathQueryWithRestriction(algo, name, restrictions, isOr)
	if strings.Contains(q, "main.") {
		name = name + " as main "
		q = db.BuildSimpleMathQueryWithRestriction(algo, name, restrictions, isOr)
	}
	i := 0
	resp, err := db.QueryAssociativeArray(q)
	if err == nil {
		for _, r := range resp {
			if y, err := strconv.Atoi(fmt.Sprintf("%v", r["result"])); err == nil {
				i += y
			}
		}
	}
	return []map[string]interface{}{
		{"result": i},
	}, err
}

func (db *Database) MathQuery(algo string, name string, naming ...string) ([]map[string]interface{}, error) {
	if db == nil || db.Conn == nil {
		db = Open(db)
		defer db.Close()
	}
	q := db.BuildMathQuery(algo, name, naming...)
	if strings.Contains(q, "main.") {
		name = name + " as main "
		q = db.BuildMathQuery(algo, name, naming...)
	}
	res, err := db.QueryAssociativeArray(q)
	return res, err
}

func (db *Database) SchemaQuery(name string) ([]map[string]interface{}, error) {
	if db == nil || db.Conn == nil {
		db = Open(db)
		defer db.Close()
	}
	return db.QueryAssociativeArray(db.BuildSchemaQuery(name))
}

func (db *Database) ListTableQuery() ([]map[string]interface{}, error) {
	if db == nil || db.Conn == nil {
		db = Open(db)
		defer db.Close()
	}
	return db.QueryAssociativeArray(db.BuildListTableQuery())
}

func (db *Database) CreateQuery(name string, record map[string]interface{}, verify func(string) (string, bool)) (int64, error) {
	if db == nil || db.Conn == nil {
		db = Open(db)
		defer db.Close()
	}
	var columns, values []string = []string{}, []string{}

	for key, element := range record {
		_, columns, values = db.BuildUpdateQuery(name, key, element, "", columns, values, false, verify)
	}
	queryConst := "SELECT tc.constraint_name FROM information_schema.table_constraints tc JOIN information_schema.constraint_column_usage ccu ON tc.constraint_name = ccu.constraint_name WHERE tc.table_name = '" + name + "' AND ccu.column_name = 'name';"
	if record["name"] != nil && record["name"] != "" {
		if i := db.QueryLen(queryConst); i > 0 {
			n := strings.ReplaceAll(fmt.Sprintf("%v", record["name"]), "'", "''")
			if res, err := db.SimpleMathQuery("COUNT", name, []interface{}{
				"LOWER(REPLACE(name::text, ' ', '')) = LOWER(REPLACE('" + n + "', ' ', ''))",
			}, false); err != nil || len(res) == 0 || fmt.Sprintf("%v", res[0]["result"]) != "0" {
				return 0, errors.New("we found a <name> already existing, it should be unique !")
			}
		}
	}
	for _, query := range db.BuildCreateQueries(name, strings.Join(values, ","), strings.Join(columns, ","), "") {
		if db.GetDriver() == PostgresDriver {
			i, err := db.QueryRow(query)
			if err != nil && strings.Contains(err.Error(), "unique") {
				if strings.Contains(err.Error(), "pkey") {
					if res, err := db.QueryAssociativeArray(
						db.BuildSelectQueryWithRestriction(name, map[string]interface{}{}, false, "MAX(id) as max"),
					); err == nil && len(res) > 0 && res[0]["max"] != nil {
						if id, err := strconv.Atoi(fmt.Sprintf("%v", res[0]["max"])); err == nil {
							record["id"] = id + 1
						}
						i, err := db.CreateQuery(name, record, verify)
						return i, err
					} else {
						return i, err
					}
				}
				splitted := strings.Split(err.Error(), "\"")
				if len(splitted) > 1 {
					constraint := splitted[1]
					field := strings.ReplaceAll(strings.ReplaceAll(constraint, name+"_", ""), "_unique", "")
					return i, errors.New("we found a <" + field + "> already existing, it should be unique !")
				}
			}
			return i, err
		} else if db.GetDriver() == MySQLDriver {
			if stmt, err := db.Prepare(query); err != nil {
				return 0, err
			} else if res, err := stmt.Exec(); err != nil {
				return 0, err
			} else if id, err := res.LastInsertId(); err != nil {
				return id, err
			}
		}
	}
	return 0, errors.New("no queries")
}

func (db *Database) CreateTableQuery(name string) error {
	if db == nil || db.Conn == nil {
		db = Open(db)
		defer db.Close()
	}
	return db.Query(db.BuildCreateTableQuery(name))
}

func (db *Database) UpdateQuery(name string, record map[string]interface{}, restriction map[string]interface{}, isOr bool) error {
	if db == nil || db.Conn == nil {
		db = Open(db)
		defer db.Close()
	}
	if record["name"] != nil && record["name"] != "" {
		if i := db.QueryLen("SELECT tc.constraint_name FROM information_schema.table_constraints tc JOIN information_schema.constraint_column_usage ccu ON tc.constraint_name = ccu.constraint_name WHERE tc.table_name = '" + name + "' AND ccu.column_name = 'name';"); i > 0 {
			n := strings.ReplaceAll(fmt.Sprintf("%v", record["name"]), "'", "''")
			if res, err := db.SimpleMathQuery("COUNT", name, []interface{}{
				"id=" + fmt.Sprintf("%v", restriction["id"]),
				"LOWER(REPLACE(name::text, ' ', '')) = LOWER(REPLACE('" + n + "', ' ', ''))",
			}, false); err != nil || len(res) == 0 || fmt.Sprintf("%v", res[0]["result"]) != "0" {
				return errors.New("we found a <name> already existing, it should be unique !")
			}
		}
	}
	q, err := db.BuildUpdateQueryWithRestriction(name, record, restriction, isOr)
	if strings.Contains(q, "main.") {
		name = name + " as main "
		q, err = db.BuildUpdateQueryWithRestriction(name, record, restriction, isOr)
	}
	if err != nil {
		return err
	}

	err = db.Query(q)
	if err != nil {
		fmt.Println(q)
	}
	if err != nil && strings.Contains(err.Error(), "unique") {
		splitted := strings.Split(err.Error(), "\"")
		if len(splitted) > 1 {
			constraint := splitted[1]
			field := strings.ReplaceAll(strings.ReplaceAll(constraint, name+"_", ""), "_unique", "")
			return errors.New("we found a <" + field + "> already existing, it should be unique !")
		}
	}
	return err
}

func (db *Database) DeleteQuery(name string, colName string) error {
	if db == nil || db.Conn == nil {
		db = Open(db)
		defer db.Close()
	}

	q := db.BuildDeleteQuery(name, colName)
	if strings.Contains(q, "main.") {
		name = name + " as main "
		q = db.BuildDeleteQuery(name, colName)
	}
	_, err := db.Conn.Exec(q)
	return err

}

/*
* Prepare a query for execution.
 */
func (db *Database) Prepare(query string) (*sql.Stmt, error) {
	if db == nil || db.Conn == nil {
		db = Open(db)
		defer db.Close()
	}
	if db.Conn == nil {
		return nil, fmt.Errorf("no connection to database")
	}
	return db.Conn.Prepare(query)
}

/*
* QueryRow executes a query that is expected to return at most one row.
 */
func (db *Database) QueryRow(query string) (int64, error) {
	if db == nil || db.Conn == nil {
		db = Open(db)
		defer db.Close()
	}
	id := int64(0)
	err := db.Conn.QueryRow(query).Scan(&id)
	return id, err
}

/*
* Query executes a query that returns multiple rows, typically a SELECT.
 */
func (db *Database) Query(query string) error {
	if db == nil || db.Conn == nil {
		db = Open(db)
		defer db.Close()
	}
	rows, err := db.Conn.Query(query)
	if err != nil {
		return err
	}
	return rows.Close()
}

func (db *Database) QueryLen(query string) int {
	if db == nil || db.Conn == nil {
		db = Open(db)
		defer db.Close()
	}
	rows, err := db.Conn.Query(query)
	if err != nil {
		return 0
	}
	count := 0
	for rows.Next() {
		count++
	}
	return count
}

/*
* QueryAssociativeArray executes a query that returns multiple rows and returns the result as an array of associative arrays.
 */
func (db *Database) QueryAssociativeArray(query string) ([]map[string]interface{}, error) {
	if db == nil || db.Conn == nil {
		db = Open(db)
		defer db.Close()
	}
	if threshold := slowQueryThreshold(); threshold > 0 {
		start := time.Now()
		defer func() {
			if d := time.Since(start); d >= threshold {
				fmt.Printf("[SLOW SQL %v] %s\n", d.Round(time.Millisecond), query)
			}
		}()
	}
	rows, err := db.Conn.Query(query)
	if err != nil {
		//fmt.Println(string(debug.Stack()))
		//fmt.Println(query)
		return nil, err
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	columnTypes, _ := rows.ColumnTypes()
	columnType := map[string]string{}
	for _, col := range columnTypes {
		columnType[col.Name()] = strings.ToUpper(col.DatabaseTypeName())
	}
	var results []map[string]interface{}
	for rows.Next() {
		if res, err := db.RowResultToMap(rows, cols, columnType); err == nil {
			results = append(results, res)
		} else {
			return nil, err
		}
	}
	return results, nil
}
