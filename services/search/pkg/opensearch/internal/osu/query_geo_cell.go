package osu

import (
	"encoding/json"
	"math"
)

// Lucene stores a geo_point as 32-bit integers, and the edges of a geohash
// cell lie on that grid. geo_bounding_box includes its upper edges, the cell
// does not: half a step down the edge is outside, the point before it inside.
var (
	latStep = 180 / math.Exp2(32)
	lonStep = 360 / math.Exp2(32)
)

// GeoCellQuery matches the points of a field inside a geohash cell, the same
// points a geohash_grid aggregation counts in it.
type GeoCellQuery struct {
	field                          string
	minLat, maxLat, minLon, maxLon float64
}

func NewGeoCellQuery(field string, minLat, maxLat, minLon, maxLon float64) *GeoCellQuery {
	return &GeoCellQuery{field: field, minLat: minLat, maxLat: maxLat, minLon: minLon, maxLon: maxLon}
}

func (q *GeoCellQuery) Map() (map[string]any, error) {
	top, right := q.maxLat, q.maxLon
	// the last cell keeps its edge: nothing lies beyond 90 or 180
	if top < 90 {
		top -= latStep / 2
	}
	if right < 180 {
		right -= lonStep / 2
	}
	return map[string]any{"geo_bounding_box": map[string]any{q.field: map[string]any{
		"top_left":     map[string]any{"lat": top, "lon": q.minLon},
		"bottom_right": map[string]any{"lat": q.minLat, "lon": right},
	}}}, nil
}

func (q *GeoCellQuery) MarshalJSON() ([]byte, error) {
	data, err := q.Map()
	if err != nil {
		return nil, err
	}
	return json.Marshal(data)
}
