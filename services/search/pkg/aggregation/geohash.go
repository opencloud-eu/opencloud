package aggregation

import (
	"fmt"
	"strings"
)

const geohashBase32 = "0123456789bcdefghjkmnpqrstuvwxyz"

// Cell is a geohash cell of a geohash aggregation, the bucket key a filter on
// a geopoint field selects. Geohash does not say which cell a point on an edge
// belongs to; both engines follow Lucene, whose geohash_grid OpenSearch answers
// with: a point on MinLat or MinLon lies in the cell, one on MaxLat or MaxLon
// in the next, except at 90 and 180.
type Cell struct {
	Geohash                        string
	MinLat, MaxLat, MinLon, MaxLon float64
}

// ParseCell reads a geohash cell as a geohash aggregation spells its keys.
func ParseCell(key string) (Cell, error) {
	if len(key) < 1 || len(key) > MaxGeohashPrecision {
		return Cell{}, fmt.Errorf("%q is no geohash cell of 1-%d characters", key, MaxGeohashPrecision)
	}
	c := Cell{Geohash: key, MinLat: -90, MaxLat: 90, MinLon: -180, MaxLon: 180}
	even := true
	for _, r := range key {
		v := strings.IndexRune(geohashBase32, r)
		if v < 0 {
			return Cell{}, fmt.Errorf("%q is no geohash cell", key)
		}
		for bit := 4; bit >= 0; bit-- {
			upper := v&(1<<bit) != 0
			if even {
				mid := (c.MinLon + c.MaxLon) / 2
				if upper {
					c.MinLon = mid
				} else {
					c.MaxLon = mid
				}
			} else {
				mid := (c.MinLat + c.MaxLat) / 2
				if upper {
					c.MinLat = mid
				} else {
					c.MaxLat = mid
				}
			}
			even = !even
		}
	}
	return c, nil
}
