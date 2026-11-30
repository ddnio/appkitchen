package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	"appkitchen/engine"
)

type recordQueries interface {
	GetRecord(app, coll, id string) (engine.Record, error)
	QueryRecordsOrdered(context.Context, string, string, engine.Record, []engine.SortField, int) ([]engine.Record, int, error)
}

type recordQuery struct {
	Where engine.Record
	Sort  []engine.SortField
	Limit int
}

func readRecordQuery(r *http.Request) (recordQuery, error) {
	query := recordQuery{Limit: -1}
	var body *struct {
		Where engine.Record   `json:"where"`
		Sort  json.RawMessage `json:"sort"`
		Limit *int            `json:"limit"`
	}
	if err := readDBJSON(r, engine.MaxRecordBytes, &body, errDBSize, errDBObject); err != nil {
		return query, err
	}
	if body == nil {
		return query, errDBObject
	}
	if body.Limit != nil {
		if *body.Limit < 0 {
			return query, engine.ErrInvalidQuery
		}
		query.Limit = *body.Limit
	}
	query.Where = body.Where
	if len(body.Sort) > 0 {
		var err error
		query.Sort, err = readQuerySort(body.Sort)
		if err != nil {
			return query, err
		}
	}
	return query, engine.ValidateRecordQuery(query.Sort, query.Limit)
}

func readQuerySort(raw []byte) ([]engine.SortField, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') {
		return nil, engine.ErrInvalidQuery
	}
	var order []engine.SortField
	for dec.More() {
		field, err := dec.Token()
		if err != nil {
			return nil, engine.ErrInvalidQuery
		}
		var direction string
		if err := dec.Decode(&direction); err != nil {
			return nil, engine.ErrInvalidQuery
		}
		order = append(order, engine.SortField{Field: field.(string), Direction: direction})
	}
	return order, nil
}
