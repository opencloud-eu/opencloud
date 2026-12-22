package osu

import (
	"encoding/json"
)

// ExistsQuery matches the documents that have an indexed value for the field.
type ExistsQuery struct {
	field string
}

// NewExistsQuery creates a query that matches the documents with a value for field.
func NewExistsQuery(field string) *ExistsQuery {
	return &ExistsQuery{field: field}
}

// Map returns the query as a map.
func (q *ExistsQuery) Map() (map[string]any, error) {
	return map[string]any{
		"exists": map[string]any{"field": q.field},
	}, nil
}

// MarshalJSON returns the query as JSON.
func (q *ExistsQuery) MarshalJSON() ([]byte, error) {
	data, err := q.Map()
	if err != nil {
		return nil, err
	}

	return json.Marshal(data)
}
