package connector

import (
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

var COUNTREQUEST = 0

var SpecialTypes = []string{"char", "text", "date", "time", "interval", "var", "blob", "set", "enum", "year", "USER-DEFINED", "url",
	"upload", "upload_multiple", "html", "link_add"}

func Quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func RemoveLastChar(s string) string {
	r := []rune(s)
	if len(r) > 0 {
		return string(r[:len(r)-1])
	}
	return string(r)
}

func FormatMathViewQuery(algo string, col string, naming ...string) string {
	resName := "result"
	if len(naming) > 0 {
		resName = naming[0]
	}
	return strings.ToUpper(algo) + "(" + col + ") as " + resName
}

func DeleteFieldInInjection(injection string, searchField string) string {
	injection = SQLInjectionProtector(injection)
	ands := strings.Split(injection, "+")
	deleteOr := ""

	for _, andUndecoded := range ands {
		and, _ := url.QueryUnescape(fmt.Sprint(andUndecoded))
		ors := strings.Split(and, "|")
		if len(ors) == 0 {
			continue
		}
		for _, or := range ors {
			keyVal, _ := Compare(or)
			if len(keyVal) != 2 {
				continue
			}
			if keyVal[0] == searchField {
				deleteOr = or
				break
			}
		}
	}
	if deleteOr != "" {
		return strings.ReplaceAll(injection, deleteOr, "")
	}
	return injection
}

func GetKeyInInjection(injection string) ([]string, []string, []string, []string) {
	injection = sqlLiteralGuard(injection)
	ands := strings.Split(injection, "+")
	keys := []string{}
	beforeSeparators := []string{}
	operators := []string{}
	vals := []string{}
	for _, andUndecoded := range ands {
		and, _ := url.QueryUnescape(fmt.Sprint(andUndecoded))
		ors := strings.Split(and, "|")
		if len(ors) == 0 {
			continue
		}
		for i, or := range ors {
			keyVal, operator := Compare(or)
			if len(keyVal) != 2 {
				continue
			}
			keys = append(keys, keyVal[0])
			if i < len(ors)-1 {
				beforeSeparators = append(beforeSeparators, "or")
			} else {
				beforeSeparators = append(beforeSeparators, "and")
			}
			operators = append(operators, operator)
			vals = append(vals, keyVal[1])
		}
	}
	return keys, vals, beforeSeparators, operators
}

func GetFieldInInjection(injection string, searchField string) (string, string, string) {
	injection = sqlLiteralGuard(injection)
	keys, vals, seps, ops := GetKeyInInjection(injection)
	for i, k := range keys {
		if k == searchField {
			return vals[i], ops[i], seps[i]
		}
	}
	return "", "", "and"
}

func FormatSQLRestrictionWhereInjection(injection string, schemaID string, getTypeAndLink func(string, string, string, func(string, string)) (string, string, string, string, string, error), special func(string, string)) string {
	alterRestr := ""
	injection = sqlLiteralGuard(injection) // each value is escaped/checked again in MakeSqlItem
	ands := strings.Split(injection, "+")
	for _, andUndecoded := range ands {
		and, _ := url.QueryUnescape(fmt.Sprint(andUndecoded))
		ors := strings.Split(and, "|")
		if len(ors) == 0 {
			continue
		}
		orRestr := ""
		for _, or := range ors {
			keyVal, operator := Compare(or)
			if len(keyVal) != 2 {
				continue
			}
			var err error
			var typ, link string

			if keyVal[0] == "id_scheme" {
				keyVal[0] = "id"
				ids := []string{}
				for _, val := range strings.Split(keyVal[1], ",") {
					id := strings.Split(val, "--")[0]
					scheme := strings.Split(val, "--")[1]
					if scheme == schemaID {
						ids = append(ids, id)
					}
				}

				if len(strings.Join(ids, ",")) > 0 {
					if len(strings.Trim(alterRestr, " ")) > 0 {
						alterRestr += " AND "
					}
					alterRestr += "id IN (" + strings.Join(ids, ", ") + ")"
				} else {
					alterRestr += "id = -1"
				}
				continue
			}

			keyVal[0], keyVal[1], operator, typ, link, err = getTypeAndLink(keyVal[0], keyVal[1], operator, special)
			if err != nil && keyVal[0] != "id" {
				continue
			}
			if len(strings.Trim(orRestr, " ")) > 0 {
				orRestr += " OR "
			}
			_, _, _, orRestr = MakeSqlItem(orRestr, typ, link, keyVal[0], keyVal[1], operator)
		}
		if len(orRestr) > 0 {
			if len(strings.Trim(alterRestr, " ")) > 0 {
				alterRestr += " AND "
			}
			alterRestr += "( " + orRestr + " )"
		}
	}
	alterRestr = strings.ReplaceAll(strings.ReplaceAll(alterRestr, " OR ()", ""), " AND ()", "")
	alterRestr = strings.ReplaceAll(strings.ReplaceAll(alterRestr, " () OR ", ""), "() AND ", "")
	alterRestr = strings.ReplaceAll(strings.ReplaceAll(alterRestr, " OR  OR ", " OR"), " AND  AND ", " AND")
	alterRestr = strings.ReplaceAll(alterRestr, "()", "")
	alterRestr = strings.ReplaceAll(alterRestr, " OR AND", "OR")
	alterRestr = strings.ReplaceAll(alterRestr, " AND OR", "OR")
	return alterRestr
}

// compareOperators maps filter-line tokens to SQL operators, longest tokens first
// so that "<:" is never mistaken for "<" or ":".
var compareOperators = []struct{ token, sql string }{
	{"<>~", " NOT LIKE "},
	{"~~", "~~"},
	{"<:", "<="},
	{">:", ">="},
	{"<>", "!="},
	{":", "="},
	{"~", " LIKE "},
	{"<", "<"},
	{">", ">"},
}

// Compare splits "key<op>value" on the FIRST operator found: keys are plain
// identifiers, so the value may freely contain ':', '<', '>' or '~'
// (e.g. timestamps "2024-01-15T10:30:00", times "10:30").
func Compare(or string) ([]string, string) {
	idx := strings.IndexAny(or, "~:<>")
	if idx < 0 {
		return []string{}, "~"
	}
	for _, op := range compareOperators {
		if strings.HasPrefix(or[idx:], op.token) {
			return []string{or[:idx], or[idx+len(op.token):]}, op.sql
		}
	}
	return []string{}, "~"
}

// isTemporalType reports whether a field type is a date/time SQL type.
func isTemporalType(typ string) bool {
	t := strings.ToLower(typ)
	return strings.Contains(t, "date") || strings.Contains(t, "time") || strings.Contains(t, "interval")
}

// makeTemporalSqlItem builds a comparison on a date/time column without LOWER()
// (which does not exist for those types). A date-only value compared to a
// timestamp column compares on the day (col::date), so "<: 2024-01-31" includes
// the whole 31st and ": 2024-01-15" matches any hour of that day.
func makeTemporalSqlItem(typ string, key string, value string, operator string) string {
	t := strings.ToLower(typ)
	if strings.Contains(operator, "LIKE") {
		return "(" + key + "::text" + operator + Quote(SQLInjectionProtector("%"+strings.Trim(value, "%")+"%")) + ")"
	}
	v := strings.TrimSpace(value)
	if strings.Contains(v, "()") || strings.ToUpper(v) == "CURRENT_TIMESTAMP" || strings.ToUpper(v) == "CURRENT_DATE" {
		return key + " " + operator + " " + SQLInjectionProtector(v)
	}
	col := key
	if strings.Contains(t, "timestamp") && len(v) == 10 {
		col = key + "::date"
	}
	return col + " " + operator + " " + Quote(SQLInjectionProtector(v))
}

func MakeSqlItem(alterRestr string, typ string, foreignName string, key string, or string, operator string) (string, string, string, string) {
	sql := or
	sql = FormatForSQL(typ, sql)
	if sql == "" && foreignName != "" && or != "" {
		// text searched by name on a link column: FormatForSQL refuses an odd
		// apostrophe for the column's numeric type ("O'Brien"), quote the raw value
		sql = quoteGuarded(or)
	}
	if sql == "" {
		return "", "", "", alterRestr
	}
	if strings.Contains(sql, "NULL") {
		operator = "IS "
	}
	if strings.Contains(or, "SELECT") {
		alterRestr += key + " " + operator + " " + sql
		return key, operator, sql, alterRestr
	}
	if foreignName == "" && isTemporalType(typ) && !strings.Contains(sql, "NULL") {
		item := makeTemporalSqlItem(typ, key, or, operator)
		alterRestr += item
		return key, operator, or, alterRestr
	}
	if foreignName != "" {
		if _, err := strconv.ParseFloat(sql, 64); err == nil || strings.Contains(sql, "NULL") {
			// numeric or NULL: keep as is
		} else if !(strings.HasPrefix(sql, "'") && strings.HasSuffix(sql, "'") && len(sql) >= 2) {
			// text searched on a link column (e.g. a user name): quote the raw value,
			// FormatForSQL refuses an odd apostrophe on a numeric column type ("O'Brien")
			if sql = quoteGuarded(or); sql == "" {
				return "", "", "", alterRestr
			}
		}
		if strings.Contains(sql, "%") {
			// LIKE
			subAlt := ""
			for _, s := range likeWords(sql) {
				if strings.ReplaceAll(s, " ", "") == "" {
					continue
				}
				if len(subAlt) > 0 {
					subAlt += " AND "
				}
				s = strings.ReplaceAll(s, "'%", "")
				s = strings.ReplaceAll(s, "%'", "")
				s = strings.ReplaceAll(s, "'", "''")
				subAlt += "(LOWER(name::text) LIKE LOWER('%" + s + "%') OR LOWER(id::text) LIKE LOWER('%" + s + "%'))"
			}
			alterRestr += key + " IN (SELECT id FROM " + foreignName + " WHERE " + subAlt + ")"
			return key, "IN", "(SELECT id FROM " + foreignName + " WHERE " + subAlt + ")", alterRestr
		} else {
			if strings.Contains(sql, "'") {
				if strings.Contains(sql, "NULL") {
					alterRestr += key + " IN (SELECT id FROM " + foreignName + " WHERE name IS " + sql + ")"
					return key, "IN", "(SELECT id FROM " + foreignName + " WHERE name IS " + sql + ")", alterRestr
				} else {
					alterRestr += key + " IN (SELECT id FROM " + foreignName + " WHERE LOWER(name::text) " + operator + " LOWER(" + sql + ") OR LOWER(id::text) " + operator + " LOWER(" + sql + "))"
					return key, "IN", "(SELECT id FROM " + foreignName + " WHERE LOWER(name::text) " + operator + " LOWER(" + sql + ") OR LOWER(id::text) " + operator + " LOWER(" + sql + "))", alterRestr
				}
			} else {
				alterRestr += key + " IN (SELECT id FROM " + foreignName + " WHERE id " + operator + " " + sql + " OR LOWER(name::text) " + operator + " LOWER(" + sql + "::text))"
				return key, "IN", "(SELECT id FROM " + foreignName + " WHERE id " + operator + " " + sql + " OR LOWER(name::text) " + operator + " LOWER(" + sql + "::text))", alterRestr
			}
		}
	} else if strings.Contains(sql, "%") && !strings.Contains(typ, "many") {
		no := "LIKE"
		if strings.Contains(operator, "NOT") || strings.Contains(operator, "!") {
			no = "NOT LIKE"
		}
		// LIKE
		subAlt := ""
		for _, s := range likeWords(sql) {
			if strings.ReplaceAll(s, " ", "") == "" {
				continue
			}
			if len(subAlt) > 0 {
				subAlt += " AND "
			}
			s = strings.ReplaceAll(s, "'%", "")
			s = strings.ReplaceAll(s, "%'", "")
			subAlt += "(LOWER(" + key + "::text) " + no + " LOWER('%" + strings.ReplaceAll(s, "'", "''") + "%'))"
		}
		alterRestr += "(" + subAlt + ")"
		return key, no, or, alterRestr
	} else {
		if strings.Contains(sql, "'") && !strings.Contains(typ, "enum") && !strings.Contains(typ, "many") {
			alterRestr += "LOWER(" + key + ") " + operator + " LOWER(" + sql + ")"
			return key, operator, or, alterRestr
		} else {
			alterRestr += key + " " + operator + " " + sql
			return key, operator, or, alterRestr
		}
	}
}

func FormatLimit(limited string, offset interface{}) string {
	if i, err := strconv.Atoi(limited); err == nil {
		limited = "LIMIT " + fmt.Sprintf("%v", i)
		if offset != nil && offset != "" {
			if i2, err := strconv.Atoi(fmt.Sprintf("%v", offset)); err == nil {
				limited += " OFFSET " + fmt.Sprintf("%v", i2)
			}
		}
	}
	return limited
}

func FormatOperatorSQLRestriction(operator interface{}, separator interface{}, name string, value interface{}, typ string) string {
	if operator == nil || separator == nil {
		return ""
	}
	filter := ""
	if len(filter) > 0 {
		filter += " " + fmt.Sprintf("%v", separator) + " "
	}
	if fmt.Sprintf("%v", operator) == "LIKE" {
		filter += "LOWER(" + name + "::text) " + fmt.Sprintf("%v", operator) + " LOWER('%" + fmt.Sprintf("%v", value) + "%')"
	} else {
		filter += name + " " + fmt.Sprintf("%v", operator) + " " + FormatForSQL(typ, value)
	}
	return filter
}

func FormatSQLRestrictionByList(SQLrestriction string, restrictions []interface{}, isOr bool) string {
	for _, v := range restrictions {
		if strings.Trim(fmt.Sprintf("%v", v), " ") == "" {
			continue
		}
		if len(strings.Trim(SQLrestriction, " ")) > 0 {
			if isOr {
				SQLrestriction += " OR "
			} else {
				SQLrestriction += " AND "
			}
		}
		SQLrestriction += fmt.Sprintf("%v", v)
	}
	return SQLrestriction
}

func FormatSQLRestrictionWhereByMap(SQLrestriction string, restrictions map[string]interface{}, isOr bool) string {
	for k, r := range restrictions {
		if r == "" {
			continue
		}
		k2 := k
		karr := strings.Split(k, "_")
		latest := karr[len(karr)-1]
		if _, err := strconv.Atoi(latest); err == nil {
			k2 = strings.ReplaceAll(k, "_"+latest, "")
		}
		isArray := r != nil && (reflect.TypeOf(r).Kind() == reflect.Slice || reflect.TypeOf(r).Kind() == reflect.Array)
		if len(SQLrestriction) > 0 && !isArray {
			if isOr {
				SQLrestriction += " OR "
			} else {
				SQLrestriction += " AND "
			}
		}

		if r == nil {
			if strings.Contains(k2, "!") {
				k2 = strings.ReplaceAll(k2, "!", "")
				SQLrestriction += k2 + " IS NOT NULL"
			} else {
				SQLrestriction += k2 + " IS NULL"
			}
		} else {
			not := strings.Contains(k2, "!")
			k2 = strings.ReplaceAll(k2, "!", "")

			if isArray == false {
				divided := strings.Split(fmt.Sprintf("%v", r), " ")
				if len(divided) > 1 && slices.Contains([]string{"SELECT", "INSERT", "UPDATE", "DELETE"}, strings.ToUpper(divided[0])) {
					if not {
						SQLrestriction += k2 + " NOT IN (" + fmt.Sprintf("%v", r) + ")"
					} else {
						SQLrestriction += k2 + " IN (" + fmt.Sprintf("%v", r) + ")"
					}

				} else if len(divided) > 1 && slices.Contains([]string{"!SELECT", "!INSERT", "!UPDATE", "!DELETE"}, strings.ToUpper(divided[0])) {
					r = strings.ReplaceAll(fmt.Sprintf("%v", r), "!SELECT", "SELECT")
					r = strings.ReplaceAll(fmt.Sprintf("%v", r), "!INSERT", "INSERT")
					r = strings.ReplaceAll(fmt.Sprintf("%v", r), "!UPDATE", "UPDATE")
					r = strings.ReplaceAll(fmt.Sprintf("%v", r), "!DELETE", "DELETE")
					SQLrestriction += k2 + " NOT IN (" + fmt.Sprintf("%v", r) + ")"
				} else if reflect.TypeOf(r).Kind() == reflect.Slice {
					if not {
						SQLrestriction += k2 + " NOT IN (" + strings.Join(r.([]string), ",") + ")"
					} else {
						SQLrestriction += k2 + " IN (" + strings.Join(r.([]string), ",") + ")"
					}
				} else if strings.Contains(fmt.Sprintf("%v", r), "SELECT") {
					SQLrestriction += k2 + " IN (" + fmt.Sprintf("%v", r) + ")"
				} else {
					if strings.Contains(k2, "'") {
						k2 = "LOWER(" + k2 + ")"
					}
					str := fmt.Sprintf("%v", r)
					if strings.Contains(k2, "'") {
						str = "LOWER(" + k2 + ")"
					}
					if not {
						SQLrestriction += k2 + "!=" + str
					} else {
						SQLrestriction += k2 + "=" + str
					}

				}
			} else {
				for _, v := range r.([]string) {
					if len(SQLrestriction) > 0 && isArray {
						if isOr {
							SQLrestriction += " OR "
						} else {
							SQLrestriction += " AND "
						}
						SQLrestriction += fmt.Sprintf("%v", v)
					}
				}
			}
		}
	}
	return SQLrestriction
}

func FormatSQLRestrictionWhere(SQLrestriction string, restriction string, verify func() bool, additionnalRestr ...string) (string, string) {
	if restriction != "" && verify() && len(restriction) > 0 {
		if len(SQLrestriction) > 0 {
			SQLrestriction += " AND "
		}
		SQLrestriction += restriction
	}
	lateAddition := ""
	for _, restr := range additionnalRestr {
		if strings.Contains(restr, " IN ") {
			if len(lateAddition) > 0 {
				lateAddition += " AND "
			}
			lateAddition += restr
			continue
		}
		if len(SQLrestriction) > 0 && len(restr) > 0 {
			SQLrestriction = restr + " AND " + SQLrestriction
		} else {
			SQLrestriction = restr
		}
	}
	return SQLrestriction, lateAddition
}

func FormatSQLOrderBy(orderBy []string, ascDesc []string, verify func(string) bool) []string {
	var order []string = []string{}
	if len(orderBy) == 0 {
		return []string{"id DESC"}
	}
	for i, el := range orderBy {
		if verify(el) && len(ascDesc) > i {
			upperAscDesc := strings.Replace(strings.ToUpper(ascDesc[i]), " ", "", -1)
			if upperAscDesc == "ASC" || upperAscDesc == "DESC" {
				order = append(order, SQLInjectionProtector(el+" "+upperAscDesc))
				continue
			}
			order = append(order, SQLInjectionProtector(el+" ASC"))
		}
	}
	return order
}

// quoteGuarded quotes a value after the literal guard ("" when refused).
func quoteGuarded(value string) string {
	if v := sqlLiteralGuard(value); v != "" {
		return Quote(v)
	}
	return ""
}

func FormatForSQL(datatype string, value interface{}) string {
	if value == nil {
		return ""
	}
	strval := fmt.Sprintf("%v", value)
	if len(strval) == 0 {
		return ""
	}
	if strval == "NULL" || strval == "NOT NULL" || strings.Contains(strval, "SELECT") {
		return strval
	}
	for _, typ := range SpecialTypes {
		if strings.Contains(datatype, typ) {
			if value == "CURRENT_TIMESTAMP" {
				return fmt.Sprint(value)
			} else {
				if strings.Contains(strings.ToUpper(datatype), "UPLOAD") {
					datatype = "varchar"
				} else if strings.Contains(strings.ToUpper(datatype), "HTML") {
					datatype = "text"
				}
				decodedValue := fmt.Sprint(value)
				if strings.Contains(strings.ToUpper(datatype), "DATE") || strings.Contains(strings.ToUpper(datatype), "TIME") {
					if len(decodedValue) > 10 {
						decodedValue = decodedValue[:10]
					}
				}
				if strings.Contains(fmt.Sprintf("%v", value), "()") {
					return strings.Replace(SQLInjectionProtector(decodedValue), "'", "''", -1)
				}
				return quoteGuarded(decodedValue)
			}
		}
	}
	if strings.Contains(strval, "%") {
		decodedValue := fmt.Sprint(value)
		return quoteGuarded(decodedValue)
	}
	return SQLInjectionProtector(strval)
}

// sqlLiteralGuard checks a value that will end up inside a quoted SQL literal
// (Quote doubles its apostrophes): an odd number of quotes is legit there
// ("l'article", "O'Brien"), only the forbidden keywords/characters are refused.
func sqlLiteralGuard(value string) string {
	notAllowedChar := []string{"«", "#", "union", ";", "%23", "%3B", "%29", "{", "}", "%7b", "%7d"}
	for _, char := range notAllowedChar {
		if strings.Contains(strings.ToLower(value), char) {
			log.Error().Msg("injection alert: not allowed " + char + " filter")
			return ""
		}
	}
	return value
}

// likeWords returns the words of a (possibly quoted) LIKE value: the wrapping
// quotes and the % are removed, but an apostrophe inside a word is kept
// ("'%l”article%'" -> ["l'article"]); callers escape each word again.
func likeWords(sql string) []string {
	v := strings.TrimSpace(sql)
	if len(v) >= 2 && strings.HasPrefix(v, "'") && strings.HasSuffix(v, "'") {
		v = strings.ReplaceAll(v[1:len(v)-1], "''", "'")
	}
	words := []string{}
	for _, w := range strings.Split(strings.ReplaceAll(v, "%", ""), " ") {
		if strings.TrimSpace(w) != "" {
			words = append(words, w)
		}
	}
	return words
}

func SQLInjectionProtector(injection string) string {
	quoteCounter := strings.Count(injection, "'")
	quoteCounter2 := strings.Count(injection, "\"")
	if (quoteCounter%2) != 0 || (quoteCounter2%2) != 0 {
		log.Error().Msg("injection alert: strange activity of quoting founded")
		return ""
	}
	notAllowedChar := []string{"«", "#", "union", ";", "%27", "%22", "%23", "%3B", "%29", "{", "}", "%7b", "%7d"}
	for _, char := range notAllowedChar {
		if strings.Contains(strings.ToLower(injection), char) {
			log.Error().Msg("injection alert: not allowed " + char + " filter")
			return ""
		}
	}
	return injection
}

func FormatEnumName(name string) string {
	return strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(strings.ToLower(name), ",", "_"), "'", ""), "(", "__"), ")", ""), " ", "")
}

func FormatReverseEnumName(name string) string {
	return strings.ReplaceAll(strings.ReplaceAll(strings.ToLower(name), "__", "('"), "_", "','") + "')"
}
