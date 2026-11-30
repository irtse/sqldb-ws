package schema_service

import (
	"encoding/json"
	"fmt"
	"runtime/debug"
	"slices"
	"sort"
	filterserv "sqldb-ws/domain/domain_service/filter"
	"sqldb-ws/domain/domain_service/view_convertor"
	schserv "sqldb-ws/domain/schema"
	ds "sqldb-ws/domain/schema/database_resources"
	"sqldb-ws/domain/schema/models"
	sm "sqldb-ws/domain/schema/models"
	servutils "sqldb-ws/domain/specialized_service/utils"
	"sqldb-ws/domain/utils"
	connector "sqldb-ws/infrastructure/connector/db"
	"strings"
)

// DONE - ~ 200 LINES - NOT TESTED
type ViewService struct {
	servutils.AbstractSpecializedService
}

func NewViewService() utils.SpecializedServiceITF {
	return &ViewService{}
}

func (s *ViewService) Entity() utils.SpecializedServiceInfo { return ds.DBView }

func (s *ViewService) VerifyDataIntegrity(record map[string]interface{}, tablename string) (map[string]interface{}, error, bool) {
	if rec, err, ok := servutils.CheckAutoLoad(tablename, record, s.Domain); ok {
		return s.AbstractSpecializedService.VerifyDataIntegrity(rec, tablename)
	} else {
		return record, err, false
	}
}

func (s *ViewService) GenerateQueryFilter(tableName string, innerestr ...string) (string, string, string, string) {
	if !s.Domain.IsSuperAdmin() {
		innerestr = append(innerestr, connector.FormatSQLRestrictionWhereByMap("", map[string]interface{}{
			"only_super_admin": false,
			utils.SpecialIDParam: s.Domain.GetDb().ClearQueryFilter().BuildSelectQueryWithRestriction(ds.DBViewAttribution.Name, map[string]interface{}{
				"is_favorize":  false,
				ds.UserDBField: s.Domain.GetUserID(),
			}, false, ds.ViewDBField),
			utils.SpecialIDParam + "_1": s.Domain.GetDb().ClearQueryFilter().BuildSelectQueryWithRestriction(ds.DBViewAttribution.Name, map[string]interface{}{
				"is_favorize": false,
				ds.EntityDBField: s.Domain.GetDb().ClearQueryFilter().BuildSelectQueryWithRestriction(ds.DBEntityUser.Name, map[string]interface{}{
					ds.UserDBField: s.Domain.GetUserID(),
				}, false, ds.EntityDBField),
			}, false, ds.ViewDBField),
		}, true))
	}

	restr, _, _, _ := filterserv.NewFilterService(s.Domain).GetQueryFilter(tableName, s.Domain.GetParams().Copy(), false, innerestr...)
	return restr, "", "", ""
}

func (s *ViewService) TransformToGenericView(results utils.Results, tableName string, dest_id ...string) (res utils.Results) {
	params := s.Domain.GetParams().Copy()
	schemas := []*models.SchemaModel{}
	if len(results) == 1 && !utils.GetBool(results[0], "is_empty") && !s.Domain.IsShallowed() {
		if res, err := s.Domain.GetDb().ClearQueryFilter().SelectQueryWithRestriction(ds.DBViewSchema.Name, map[string]interface{}{
			ds.ViewDBField: results[0][utils.SpecialIDParam],
		}, false); err == nil {
			for _, r := range res {
				if sch, err := schserv.GetSchemaByID(utils.GetInt(r, ds.SchemaDBField)); err == nil {
					schemas = append(schemas, &sch)
				}
			}
		}
	}
	channel := make(chan utils.Record, len(results))
	for _, record := range results {
		// each goroutine works on its own domain copy: the DB query state
		// (restriction, union, ...) and the Own/Empty flags are per-record.
		iso := *s
		iso.Domain = s.Domain.Isolated()
		go func(record utils.Record) {
			defer func() {
				if r := recover(); r != nil {
					fmt.Printf("panic in view transform: %v\n%s\n", r, debug.Stack())
					channel <- nil
				}
			}()
			iso.TransformToView(schemas, record, false, nil, params.Copy(), channel, dest_id...)
		}(record)
	}
	for range results {
		if rec := <-channel; rec != nil {
			res = append(res, rec)
		}
	}
	// keep the parent domain flags as they were set before goroutine isolation.
	if len(results) > 0 {
		last := results[len(results)-1]
		s.Domain.SetOwn(last.GetBool("own_view"))
		s.Domain.HandleRecordAttributes(last)
	}
	if len(res) > 0 && !s.Domain.GetEmpty() && !s.Domain.IsShallowed() {
		for _, schema := range schemas {
			typ := models.ViewFieldModel{
				Label:    "type",
				Type:     "enum__" + strings.ReplaceAll(schema.Label, "_", " "),
				Index:    2,
				Readonly: true,
				Active:   true,
			}
			for _, v := range schema.Fields {
				if utils.ToMap(res[0]["schema"])[v.Name] == nil {
					var m map[string]interface{}
					b, _ := json.Marshal(v)
					json.Unmarshal(b, &m)
					if v.GetLink() > 0 {
						// same paths as a regular view field, otherwise the front has no list
						// to pick values from (filters on link / many-to-many fields stay empty)
						f := models.ViewFieldModel{Type: utils.TransformType(v.Type)}
						view_convertor.NewViewConvertor(s.Domain).ProcessLinkedSchema(&f, v, schema.Name, *schema)
						m["action_path"], m["values_path"] = f.ActionPath, f.LinkPath
					}
					utils.ToMap(res[0]["schema"])[v.Name] = m
					res[0]["order"] = append(res[0]["order"].([]interface{}), v.Name)
				}
			}
			if utils.ToMap(res[0]["schema"])["type"] == nil {
				utils.ToMap(res[0]["schema"])["type"] = typ
			} else {
				typ = utils.ToMap(res[0]["schema"])["type"].(models.ViewFieldModel)
				typ.Type += "_" + strings.ReplaceAll(schema.Label, "_", " ")
				utils.ToMap(res[0]["schema"])["type"] = typ
			}
			res[0]["multi_view_path"] = append(res[0]["multi_view_path"].([]interface{}), utils.BuildPath(schema.Name, utils.ReservedParam))
		}
		o := []interface{}{"type"}
		o = append(o, utils.ToList(res[0]["order"])...)
		res[0]["order"] = o
	}
	sort.SliceStable(res, func(i, j int) bool {
		return utils.ToInt64(res[i]["index"]) <= utils.ToInt64(res[j]["index"])
	})
	return
}

func (s *ViewService) filterFilterLine(schema *models.SchemaModel, line string, operator string, params utils.Params, delete bool) (bool, utils.Params) {
	ok := false
	if operator == "=" {
		if schema.Label == line || schema.Name == line {
			ok = true
			if delete {
				params.Delete(func(s string) bool { return s == utils.RootFilterLine })
			}
		}
	} else if schema.Name != line && schema.Label != line {
		ok = true
		if delete {
			params.Delete(func(s string) bool { return s == utils.RootFilterLine })
		}
	}
	return ok, params
}

func (s *ViewService) TransformToView(schemas []*models.SchemaModel, record utils.Record, multiple bool, schema *models.SchemaModel, domainParams utils.Params,
	channel chan utils.Record, dest_id ...string) {
	s.Domain.SetOwn(record.GetBool("own_view"))
	if schema == nil {
		if s, err := schserv.GetSchemaByID(utils.GetInt(record, ds.SchemaDBField)); err == nil {
			schema = &s
		}
	}
	rschemas := []*models.SchemaModel{}
	if line, ok := domainParams.Get(utils.RootFilterLine); ok {
		var ok bool
		if val, operator, separator := connector.GetFieldInInjection(line, "type"); val != "" {
			if ok, domainParams = s.filterFilterLine(schema, val, operator, domainParams, separator != "and"); !ok {
				schema = nil
			}
			for _, sch := range schemas {
				if ok, domainParams = s.filterFilterLine(sch, val, operator, domainParams, separator != "and"); ok {
					rschemas = append(rschemas, sch)
				}
			}
			if schema == nil {
				if len(rschemas) > 0 {
					schema = rschemas[len(rschemas)-1]
					rschemas = rschemas[0:(len(rschemas) - 1)]
				} else {
					channel <- nil
					return
				}
			}
			schemas = rschemas
		}
		if keys, _, seps, _ := connector.GetKeyInInjection(line); len(keys) > 0 {
			rschemas := []*models.SchemaModel{}
			for _, sch := range schemas {
				if sch != nil && schemaMatchesFilterKeys(sch, keys, seps) && !slices.Contains(rschemas, sch) {
					rschemas = append(rschemas, sch)
				}
			}
			schemas = rschemas
			// the main schema must also carry the filtered fields, otherwise its
			// condition would be silently dropped and it would return every row.
			if schema != nil && !schemaMatchesFilterKeys(schema, keys, seps) {
				schema = nil
				if len(schemas) > 0 {
					schema = schemas[len(schemas)-1]
					schemas = schemas[:len(schemas)-1]
				}
			}
		}
	}

	dp := domainParams.Copy()
	if schema == nil {
		channel <- nil
	} else {
		// retrive additionnal view to combine to the main... add a type can be filtered by a filter line
		// add type onto order and schema plus verify if filter not implied.
		// may regenerate to get limits... for file... for type and for dest_table_id if needed.
		s.Domain.HandleRecordAttributes(record)
		rec := NewViewFromRecord(*schema, record)
		s.addFavorizeInfo(record, rec)

		params := utils.GetRowTargetParameters(schema.Name, s.combineDestinations(dest_id))
		params = params.EnrichCondition(dp.Values, func(k string) bool {
			_, ok := params.Values[k]
			return !ok && k != "new" && !strings.Contains(k, "dest_table") && k != "id"
		})
		_, view, dir := s.getFilterDetails(record, schema)
		params.UpdateParamsWithFilters(view, dir)
		params.EnrichCondition(dp.Values, func(k string) bool {
			return k != utils.RootRowsParam && k != utils.SpecialIDParam && k != utils.RootTableParam
		})
		dp.Delete(func(k string) bool {
			return k == utils.RootRowsParam || k == utils.SpecialIDParam || k == utils.RootTableParam || k == utils.SpecialSubIDParam
		})
		if _, ok := record["group_by"]; ok {
			if field, err := schema.GetFieldByID(record.GetInt("group_by")); err == nil {
				params.Set(utils.RootGroupBy, field.Name)
			}
		}
		if f, ok := dp.Get(utils.RootGroupBy); ok {
			params.Set(utils.RootGroupBy, f)
			rec["group_by"] = f
		}
		datas := utils.Results{}
		if shal, ok := s.Domain.GetParams().Get(utils.RootShallow); !ok || shal != "enable" {
			if len(schemas) > 0 {
				schemas = append(schemas, schema)
			}
			params, datas, rec["max"] = s.fetchData(schemas, schema.Name, params, record)
		}
		newOrder := strings.Split(view, ",")
		record, rec, newOrder = s.processData(rec, schemas, datas, schema, record, newOrder, params)
		if len(newOrder) > 0 {
			rec["order"] = newOrder
		}
		// complexify to verify if a request is active about... then... to redirect on...
		rec["export_path"] = "/" + utils.MAIN_PREFIX + "/" + ds.DBView.Name + "?rows=" + utils.ToString(record[utils.SpecialIDParam])
		rec["link_path"] = "/" + utils.MAIN_PREFIX + "/" + ds.DBView.Name + "?rows=" + utils.ToString(record[utils.SpecialIDParam])
		if _, ok := record["group_by"]; ok { // express by each column we are foldered TODO : if not in view add it
			field, err := schema.GetFieldByID(record.GetInt("group_by"))
			if err == nil {
				rec["group_by"] = field.Name
			}
		}
		if f, ok := domainParams.Get(utils.RootGroupBy); ok {
			rec["group_by"] = f
		}
		if !multiple && !slices.Contains(utils.ToList(rec["actions"]), "delete") {
			if s.Domain.IsOwn(false, false, s.Domain.GetMethod()) {
				rec["actions"] = append(utils.ToList(rec["actions"]), "delete")
			}
		}
		channel <- rec
	}
}

// this filter a view only with its property
func (s *ViewService) getFilter(rec utils.Record, record utils.Record, values map[string]interface{}, schema *sm.SchemaModel) (utils.Record, utils.Record, map[string]interface{}) {
	if record[ds.FilterDBField] != nil && s.Domain.GetEmpty() {
		if fields, err := s.Domain.GetDb().ClearQueryFilter().SelectQueryWithRestriction(ds.DBFilterField.Name, map[string]interface{}{
			ds.FilterDBField + "_1": s.Domain.GetDb().ClearQueryFilter().BuildSelectQueryWithRestriction(ds.DBFilter.Name, map[string]interface{}{
				"is_view":              false,
				"dashboard_restricted": false,
			}, false, utils.SpecialIDParam),
			ds.FilterDBField: record[ds.FilterDBField],
		}, false); err == nil && len(fields) > 0 {
			for _, f := range fields {
				ff, err := schema.GetFieldByID(utils.GetInt(f, ds.SchemaFieldDBField))
				if err != nil {
					continue
				}
				if val, ok := utils.ToMap(rec["schema"])[ff.Name]; ok {
					utils.ToMap(val)["readonly"] = true
					values[ff.Name] = f["value"]
				}
			}
		}
	}
	return rec, record, values
}

func (s *ViewService) addFavorizeInfo(record utils.Record, rec utils.Record) utils.Record {
	rec["favorize_body"] = utils.Record{
		ds.ViewDBField: record.GetInt(utils.SpecialIDParam),
		ds.UserDBField: s.Domain.GetUserID(),
		"is_favorize":  true,
	}
	rec["favorize_path"] = fmt.Sprintf("/%s/%s?%s=%s",
		utils.MAIN_PREFIX, ds.DBViewAttribution.Name, utils.RootRowsParam, utils.ReservedParam)

	attributions, _ := s.Domain.GetDb().ClearQueryFilter().SelectQueryWithRestriction(
		ds.DBViewAttribution.Name,
		map[string]interface{}{
			"is_favorize":  true,
			ds.UserDBField: s.Domain.GetUserID(),
			ds.ViewDBField: record[utils.SpecialIDParam],
		}, false)
	rec["is_favorize"] = len(attributions) > 0
	return rec
}

func (s *ViewService) combineDestinations(dest_id []string) string {
	return strings.Join(dest_id, ",")
}

func (s *ViewService) getFilterDetails(record utils.Record, schema *models.SchemaModel) (string, string, string) {
	filter := utils.GetString(record, ds.FilterDBField)
	viewFilter := utils.GetString(record, ds.ViewFilterDBField)
	sqlFilter, view, _, dir, _, _, _ := filterserv.NewFilterService(s.Domain).GetFilterForQuery(
		filter, viewFilter, *schema, s.Domain.GetParams())
	return sqlFilter, view, dir
}
func (s *ViewService) fetchData(unionsAlls []*models.SchemaModel, tablename string, params utils.Params, record utils.Record) (utils.Params, utils.Results, int64) {
	datas := utils.Results{}
	max := int64(0)
	if !s.Domain.GetEmpty() {
		f := filterserv.NewFilterService(s.Domain)
		f.FieldOrder = []models.FieldModel{}
		fields := []string{}
		for _, s := range unionsAlls {
			for _, ff := range s.Fields {
				if !slices.Contains(fields, ff.Name) {
					fields = append(fields, ff.Name)
					f.FieldOrder = append(f.FieldOrder, ff)
				}
			}
		}
		us := []string{}
		for i, union := range unionsAlls {
			if union.Name == tablename {
				continue
			}
			sqlFilter := ""
			if sch, err := schserv.GetSchema(union.Name); err == nil {
				sqlFilter, _, _ = s.getFilterDetails(record, &sch)
			}
			sqlrestr, _, _, sqlview := f.GetQueryFilter(union.Name, params, false, sqlFilter)
			s.Domain.GetDb().ClearQueryFilter()
			s.Domain.GetDb().SetSQLView(sqlview)
			s.Domain.GetDb().SetSQLRestriction(sqlrestr)
			q := s.Domain.GetDb().BuildSelectQueryWithRestriction(union.Name, map[string]interface{}{}, false)
			if strings.Contains(q, "main") {
				q = s.Domain.GetDb().BuildSelectQueryWithRestriction(union.Name+" as main", map[string]interface{}{}, false)
			}
			ss := strings.ReplaceAll(strings.ReplaceAll(q, "main.", "main"+fmt.Sprintf("%v", i)+"."),
				"as main", "as main"+fmt.Sprintf("%v", i))
			us = append(us, ss)
			res, err := s.Domain.GetDb().SimpleMathQuery("COUNT", union.Name, []interface{}{}, false)
			if !(len(res) == 0 || err != nil || res[0]["result"] == nil) {
				max += utils.ToInt64(res[0]["result"])
			}
		}
		sqlFilter := ""
		if sch, err := schserv.GetSchema(tablename); err == nil {
			sqlFilter, _, _ = s.getFilterDetails(record, &sch)
		}
		sqlrestr, sqlorder, sqllimit, sqlview := f.GetQueryFilter(tablename, params, false, sqlFilter)
		s.Domain.GetDb().ClearQueryFilter()

		s.Domain.GetDb().SetSQLRestriction(sqlrestr)
		s.Domain.GetDb().SetSQLUnionAll(us)

		res, err := s.Domain.GetDb().SimpleMathQuery("COUNT", tablename, []interface{}{}, false)
		if !(len(res) == 0 || err != nil || res[0]["result"] == nil) {
			max += utils.ToInt64(res[0]["result"])
		}
		s.Domain.GetDb().ClearQueryFilter()
		s.Domain.GetDb().SetSQLView(sqlview)
		s.Domain.GetDb().SetSQLOrder(sqlorder)
		s.Domain.GetDb().SetSQLLimit(sqllimit)
		s.Domain.GetDb().SetSQLRestriction(sqlrestr)
		s.Domain.GetDb().SetSQLUnionAll(us)

		dd, _ := s.Domain.GetDb().SelectQueryWithRestriction(tablename, map[string]interface{}{}, false)
		for _, d := range dd {
			datas = append(datas, d)
		}
	}
	return params, datas, max
}

func (s *ViewService) processData(rec utils.Record, schemas []*models.SchemaModel, datas utils.Results, schema *sm.SchemaModel,
	record utils.Record, newOrder []string, params utils.Params) (utils.Record, utils.Record, []string) {
	if utils.Compare(record["is_empty"], true) {
		datas = append(datas, utils.Record{})
	}
	if !s.Domain.IsShallowed() {
		treated := view_convertor.NewViewConvertor(s.Domain).TransformToView(schemas, datas, schema.Name, false, params)
		if len(treated) == 0 {
			return record, rec, newOrder
		}
		rec["schema"] = s.extractSchema(utils.ToMap(treated[0]["schema"]), record, schema, params, newOrder)
		for k, v := range treated[0] {
			if v == nil {
				continue
			}
			switch k {
			case "items":
				rec, newOrder = s.extractItems(utils.ToList(v), k, rec, record, schema, params)
			default:
				if recValue, exists := rec[k]; !exists || recValue == "" {
					rec[k] = v
				}
			}
		}
	}
	return record, rec, newOrder
}

func (s *ViewService) extractSchema(value map[string]interface{}, record utils.Record, schema *sm.SchemaModel,
	params utils.Params, newOrder []string) map[string]interface{} {
	newV := map[string]interface{}{}
	for fieldName, field := range value {
		if fieldName != ds.WorkflowDBField && schema.Name == ds.DBRequest.Name && utils.Compare(record["is_empty"], true) {
			continue
		}
		col, ok := params.Get(utils.RootColumnsParam)
		utils.ToMap(field)["active"] = !ok || col == "" || slices.Contains(newOrder, fieldName) || strings.Contains(col, fieldName)
		newV[fieldName] = field
	}
	return newV
}

func (s *ViewService) extractItems(value []interface{}, key string, rec utils.Record, record utils.Record,
	schema *sm.SchemaModel, params utils.Params) (utils.Record, []string) {
	newOrder := []string{}
	newItem := []interface{}{}
	for _, item := range value {
		values := utils.ToMap(item)["values"]
		if len(s.Domain.DetectFileToSearchIn()) > 0 {
			isOK := false
			for search, field := range s.Domain.DetectFileToSearchIn() {
				filePath := utils.GetString(utils.ToMap(values), field)
				if !strings.Contains(filePath, "/mnt/files/") {
					filePath = "/mnt/files/" + filePath
				}
				uComp, err := utils.UncompressGzip(filePath)
				if err != nil {
					continue
				}

				if !utils.SearchInFile(uComp, search) {
					utils.DeleteUncompressed(uComp)
					continue
				}
				utils.DeleteUncompressed(uComp)
				isOK = true
				break
			}
			if !isOK {
				continue
			}
		}
		if line, ok := params.Get(utils.RootFilterLine); ok {
			if val, operator, _ := connector.GetFieldInInjection(line, ds.DestTableDBField); val != "" && utils.GetString(utils.ToMap(values), ds.DestTableDBField) != "" {
				if schemaDest, err := schserv.GetSchemaByID(utils.GetInt(utils.ToMap(values), ds.SchemaDBField)); err == nil {
					cmd := "name" + operator + val
					if strings.Contains(operator, "LIKE") {
						cmd = "name::text " + operator + val
					}
					if res, err := s.Domain.GetDb().ClearQueryFilter().SelectQueryWithRestriction(schemaDest.Name, []string{
						"id = " + utils.GetString(utils.ToMap(values), ds.DestTableDBField), cmd,
					}, false); err == nil && len(res) == 0 {
						continue
					}
				}
			}
		}
		if utils.Compare(rec["is_list"], true) {
			path := utils.RootRowsParam
			if strings.Contains(path, ds.DBView.Name) {
				path = utils.RootDestTableIDParam
			}
			schemaID := utils.ToMap(item)["schema_id"]
			if sch, err := models.GetSchemaByID(utils.ToInt64(schemaID)); err == nil {
				utils.ToMap(item)["link_path"] = fmt.Sprintf("/%s/%s?%s=%v", utils.MAIN_PREFIX, sch.Name,
					utils.RootRowsParam, utils.ToMap(values)[utils.SpecialIDParam])
			}
		}
		rec, record, values = s.getFilter(rec, record, utils.ToMap(values), schema)
		newOrder, values = view_convertor.GetOrder(schema, record, utils.ToMap(values), newOrder, s.Domain)
		newItem = append(newItem, item)
		// here its to format by filter depending on task running about this document of viewing, if enable.
	}
	if rec[key] == nil {
		rec[key] = newItem
	} else {
		rec[key] = append(rec[key].([]interface{}), newItem...)
	}
	return rec, newOrder
}

func (s *ViewService) Sort(results []interface{}, p utils.Params) []interface{} {
	order := []string{}
	direction := []string{}
	if orderBy, ok := p.Values[utils.RootOrderParam]; ok {
		if dir, ok2 := p.Values[utils.RootDirParam]; ok2 {
			direction = strings.Split(utils.ToString(dir), ",")
		}
		for i, o := range strings.Split(utils.ToString(orderBy), ",") {
			if len(direction) > i {
				order = append(order, o+" "+direction[i])
			}
		}
	}
	sort.Slice(results, func(i, j int) bool {
		for _, o := range order {
			m := utils.ToMap(utils.ToMap(results[i])["values"])
			m2 := utils.ToMap(utils.ToMap(results[j])["values"])
			o2 := strings.Split(o, " ")[0]
			if m[o2] != m2[o2] {
				if strings.Contains(strings.ToLower(o), "asc") {
					return fmt.Sprintf("%v", m[o2]) < fmt.Sprintf("%v", m2[o2])
				} else {
					return fmt.Sprintf("%v", m[o2]) > fmt.Sprintf("%v", m2[o2])
				}
			}
		}
		return true
	})
	names := []string{}
	for _, r := range results {
		names = append(names, fmt.Sprintf("%v", utils.ToMap(utils.ToMap(r)["values"])["name"]))
	}
	return results
}

// filterLinePseudoKeys are filter_line keys that are not schema fields.
var filterLinePseudoKeys = []string{"type", "id", "id_scheme", ds.DestTableDBField, ds.SchemaDBField}

// schemaMatchesFilterKeys reports whether a schema can honour a filter_line:
// every AND group must contain at least one key whose root field
// ("authors" for "authors.authors") exists on the schema.
// seps[i] is "or" when key i is followed by another key of the same OR group.
func schemaMatchesFilterKeys(sch *models.SchemaModel, keys []string, seps []string) bool {
	groupOK := false
	for i, k := range keys {
		root := strings.Split(k, ".")[0]
		if slices.Contains(filterLinePseudoKeys, root) || sch.HasField(root) {
			groupOK = true
		}
		if i >= len(seps) || seps[i] != "or" { // end of an OR group
			if !groupOK {
				return false
			}
			groupOK = false
		}
	}
	return true
}
