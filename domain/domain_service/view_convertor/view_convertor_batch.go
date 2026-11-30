package view_convertor

import (
	"fmt"
	"strconv"
	"strings"

	scheme "sqldb-ws/domain/schema"
	ds "sqldb-ws/domain/schema/database_resources"
	sm "sqldb-ws/domain/schema/models"
	"sqldb-ws/domain/utils"
)

type pageBatch struct {
	links       map[string]map[string]utils.Record // table -> id -> row
	linksLoaded map[string]map[string]bool         // table -> ids queried

	seen       map[string]map[string]bool // schemaID -> dest ids already read by the user
	seenLoaded map[string]map[string]bool

	sharedTo     map[string]map[string][]string // schemaID -> dest id -> user names
	sharedBy     map[string]map[string][]string
	sharedLoaded map[string]map[string]bool
}

func newPageBatch() *pageBatch {
	return &pageBatch{
		links: map[string]map[string]utils.Record{}, linksLoaded: map[string]map[string]bool{},
		seen: map[string]map[string]bool{}, seenLoaded: map[string]map[string]bool{},
		sharedTo: map[string]map[string][]string{}, sharedBy: map[string]map[string][]string{},
		sharedLoaded: map[string]map[string]bool{},
	}
}

// intIDs keeps only the values that are plain integers (safe to inline in SQL).
func intIDs(ids map[string]bool) []string {
	out := make([]string, 0, len(ids))
	for id := range ids {
		if _, err := strconv.ParseInt(id, 10, 64); err == nil {
			out = append(out, id)
		}
	}
	return out
}

func markLoaded(loaded map[string]map[string]bool, key string, ids []string) {
	if loaded[key] == nil {
		loaded[key] = map[string]bool{}
	}
	for _, id := range ids {
		loaded[key][id] = true
	}
}

// preload runs the batched queries for the records of a page.
// schemaOf returns the schema used to convert each record.
func (v *ViewConvertor) preload(results utils.Results, schemaOf func(int) *sm.SchemaModel, isEmpty bool) *pageBatch {
	b := newPageBatch()
	if isEmpty || len(results) < 2 {
		return b // nothing to gain on a single record
	}
	linkIDs := map[string]map[string]bool{} // table -> ids
	rowIDs := map[string]map[string]bool{}  // schemaID -> record ids
	shareable := map[string]bool{}          // schemaID -> Shared() batchable
	for i, record := range results {
		sch := schemaOf(i)
		if sch == nil {
			continue
		}
		if id := record.GetString(utils.SpecialIDParam); id != "" {
			if rowIDs[sch.ID] == nil {
				rowIDs[sch.ID] = map[string]bool{}
			}
			rowIDs[sch.ID][id] = true
			// Shared() adds a second condition for schemas carrying dest_table/schema fields.
			shareable[sch.ID] = !(sch.HasField(ds.DestTableDBField) && sch.HasField(ds.SchemaDBField))
		}
		for _, field := range sch.Fields {
			if field.GetLink() <= 0 || strings.Contains(field.Type, "many") {
				continue
			}
			val := record.GetString(field.Name)
			if val == "" {
				continue
			}
			link := scheme.GetTablename(utils.ToString(field.Link))
			if link == "" {
				continue
			}
			if linkIDs[link] == nil {
				linkIDs[link] = map[string]bool{}
			}
			linkIDs[link][val] = true
		}
	}
	db := v.Domain.GetDb()

	// link fields: one query per linked table instead of one per row and field.
	for table, set := range linkIDs {
		ids := intIDs(set)
		if len(ids) == 0 {
			continue
		}
		res, err := db.QueryAssociativeArray(fmt.Sprintf(
			"SELECT * FROM %s WHERE %s IN (%s) AND (active=true)", table, utils.SpecialIDParam, strings.Join(ids, ",")))
		if err != nil {
			continue
		}
		b.links[table] = map[string]utils.Record{}
		for _, r := range res {
			b.links[table][utils.ToString(r[utils.SpecialIDParam])] = r
		}
		markLoaded(b.linksLoaded, table, ids)
	}

	userID := v.Domain.GetUserID()
	if _, err := strconv.ParseInt(userID, 10, 64); err != nil {
		return b
	}
	for schemaID, set := range rowIDs {
		ids := intIDs(set)
		if _, err := strconv.ParseInt(schemaID, 10, 64); err != nil || len(ids) == 0 {
			continue
		}
		in := strings.Join(ids, ",")

		// history.GetNew: rows already read (no write, no update) by the user.
		if res, err := db.QueryAssociativeArray(fmt.Sprintf(
			"SELECT %s FROM %s WHERE write=false AND \"update\"=false AND %s=%s AND %s=%s AND %s IN (%s) AND (active=true)",
			ds.DestTableDBField, ds.DBDataAccess.Name,
			ds.SchemaDBField, schemaID, ds.UserDBField, userID, ds.DestTableDBField, in)); err == nil {
			b.seen[schemaID] = map[string]bool{}
			for _, r := range res {
				b.seen[schemaID][utils.ToString(r[ds.DestTableDBField])] = true
			}
			markLoaded(b.seenLoaded, schemaID, ids)
		}

		// Shared(): who I shared each row to, and who shared it to me.
		if shareable[schemaID] {
			v.preloadSharedRows(b, schemaID, userID, ids)
		}
	}
	return b
}

func (v *ViewConvertor) preloadSharedRows(b *pageBatch, schemaID string, userID string, ids []string) {
	db := v.Domain.GetDb()
	shared := "shared_" + ds.UserDBField
	shares, err := db.QueryAssociativeArray(fmt.Sprintf(
		"SELECT %s, %s, %s FROM %s WHERE %s=%s AND (%s=%s OR %s=%s) AND %s IN (%s) AND (active=true)",
		ds.DestTableDBField, ds.UserDBField, shared, ds.DBShare.Name,
		ds.SchemaDBField, schemaID, ds.UserDBField, userID, shared, userID,
		ds.DestTableDBField, strings.Join(ids, ",")))
	if err != nil {
		return
	}
	toIDs, byIDs, userIDs := map[string][]string{}, map[string][]string{}, map[string]bool{}
	for _, s := range shares {
		dest := utils.ToString(s[ds.DestTableDBField])
		if utils.ToString(s[ds.UserDBField]) == userID {
			toIDs[dest] = append(toIDs[dest], utils.ToString(s[shared]))
			userIDs[utils.ToString(s[shared])] = true
		}
		if utils.ToString(s[shared]) == userID {
			byIDs[dest] = append(byIDs[dest], utils.ToString(s[ds.UserDBField]))
			userIDs[utils.ToString(s[ds.UserDBField])] = true
		}
	}
	names := map[string]string{}
	if uids := intIDs(userIDs); len(uids) > 0 {
		users, err := db.QueryAssociativeArray(fmt.Sprintf(
			"SELECT %s, name FROM %s WHERE %s IN (%s) AND (active=true)",
			utils.SpecialIDParam, ds.DBUser.Name, utils.SpecialIDParam, strings.Join(uids, ",")))
		if err != nil {
			return
		}
		for _, u := range users {
			names[utils.ToString(u[utils.SpecialIDParam])] = utils.GetString(u, "name")
		}
	}
	resolve := func(m map[string][]string) map[string][]string {
		out := map[string][]string{}
		for dest, uids := range m {
			seen := map[string]bool{}
			for _, uid := range uids {
				if n, ok := names[uid]; ok && !seen[uid] {
					seen[uid] = true
					out[dest] = append(out[dest], n)
				}
			}
		}
		return out
	}
	b.sharedTo[schemaID] = resolve(toIDs)
	b.sharedBy[schemaID] = resolve(byIDs)
	markLoaded(b.sharedLoaded, schemaID, ids)
}

func (b *pageBatch) link(table string, id string) (utils.Record, bool) {
	if b == nil || !b.linksLoaded[table][id] {
		return nil, false
	}
	r, ok := b.links[table][id]
	if !ok {
		return nil, true // queried, not found (or inactive)
	}
	return r, true
}

func (b *pageBatch) isNew(schemaID string, id string) (bool, bool) {
	if b == nil || !b.seenLoaded[schemaID][id] {
		return false, false
	}
	return !b.seen[schemaID][id], true
}

func (b *pageBatch) shared(schemaID string, id string, from bool) ([]string, bool) {
	if b == nil || !b.sharedLoaded[schemaID][id] {
		return nil, false
	}
	m := b.sharedTo
	if from {
		m = b.sharedBy
	}
	if users := m[schemaID][id]; users != nil {
		return users, true
	}
	return []string{}, true
}
