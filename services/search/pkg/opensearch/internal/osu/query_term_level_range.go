package osu

import (
	"encoding/json"
	"errors"
	"time"
)

// RangeQuery matches documents whose field value lies inside the bounds.
type RangeQuery[T time.Time | string | float64] struct {
	field  string
	gt     *T
	gte    *T
	lt     *T
	lte    *T
	params *RangeQueryParams
}

type RangeQueryParams struct {
	Format   string  `json:"format,omitempty"`
	Relation string  `json:"relation,omitempty"`
	Boost    float32 `json:"boost,omitempty"`
	TimeZone string  `json:"time_zone,omitempty"`
}

// NewRangeQuery creates a range query for the given field.
func NewRangeQuery[T time.Time | string | float64](field string) *RangeQuery[T] {
	return &RangeQuery[T]{field: field}
}

func (q *RangeQuery[T]) Params(v *RangeQueryParams) *RangeQuery[T] {
	q.params = v
	return q
}

func (q *RangeQuery[T]) Gt(v T) *RangeQuery[T] {
	q.gt = &v
	return q
}

func (q *RangeQuery[T]) Gte(v T) *RangeQuery[T] {
	q.gte = &v
	return q
}

func (q *RangeQuery[T]) Lt(v T) *RangeQuery[T] {
	q.lt = &v
	return q
}

func (q *RangeQuery[T]) Lte(v T) *RangeQuery[T] {
	q.lte = &v
	return q
}

func (q *RangeQuery[T]) Map() (map[string]any, error) {
	if q.gt != nil && q.gte != nil {
		return nil, errors.New("cannot set both gt and gte in RangeQuery")
	}

	if q.lt != nil && q.lte != nil {
		return nil, errors.New("cannot set both lt and lte in RangeQuery")
	}

	base, err := newBase(q.params)
	if err != nil {
		return nil, err
	}

	for key, bound := range map[string]*T{"gt": q.gt, "gte": q.gte, "lt": q.lt, "lte": q.lte} {
		if bound != nil {
			base[key] = *bound
		}
	}

	if isEmpty(base) {
		return nil, nil
	}

	return map[string]any{
		"range": map[string]any{
			q.field: base,
		},
	}, nil
}

func (q *RangeQuery[T]) MarshalJSON() ([]byte, error) {
	data, err := q.Map()
	if err != nil {
		return nil, err
	}
	return json.Marshal(data)
}
