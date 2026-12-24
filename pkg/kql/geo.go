package kql

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/opencloud-eu/opencloud/pkg/ast"
)

// radiusUnits maps a distance suffix to its length in meters. Ordered longest
// first so parseRadius matches "km"/"mi" before the bare "m".
var radiusUnits = []struct {
	suffix string
	meters float64
}{
	{"km", 1000},
	{"mi", 1609.344},
	{"m", 1},
}

const (
	geoDistance = "geo.distance"
	geoBBox     = "geo.bbox"
	geoPolygon  = "geo.polygon"
)

func geoErr(predicate, format string, args ...any) error {
	return &GeoPredicateError{Predicate: predicate, Reason: fmt.Sprintf(format, args...)}
}

func parseFinite(predicate, s string) (float64, error) {
	s = strings.TrimSpace(s)
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, geoErr(predicate, "%q is not a number", s)
	}
	return v, nil
}

// parseRadius parses a distance like "5km", "500m" or "3mi" into meters.
func parseRadius(s string) (float64, error) {
	s = strings.TrimSpace(s)
	for _, u := range radiusUnits {
		if num, ok := strings.CutSuffix(s, u.suffix); ok {
			v, err := parseFinite(geoDistance, num)
			if err != nil {
				return 0, err
			}
			meters := v * u.meters
			if meters <= 0 || math.IsInf(meters, 0) {
				return 0, geoErr(geoDistance, "radius %q must be greater than zero", s)
			}
			return meters, nil
		}
	}
	return 0, geoErr(geoDistance, "radius %q needs a unit (km, m, mi)", s)
}

func parseLat(predicate, s string) (float64, error) {
	v, err := parseFinite(predicate, s)
	if err != nil {
		return 0, err
	}
	if v < -90 || v > 90 {
		return 0, geoErr(predicate, "latitude %v is outside -90..90", v)
	}
	return v, nil
}

func parseLon(predicate, s string) (float64, error) {
	v, err := parseFinite(predicate, s)
	if err != nil {
		return 0, err
	}
	if v < -180 || v > 180 {
		return 0, geoErr(predicate, "longitude %v is outside -180..180", v)
	}
	return v, nil
}

// parseGeoDistanceArgs parses "lat, lon, radius".
func parseGeoDistanceArgs(s string) (lat, lon, radius float64, err error) {
	parts := strings.Split(s, ",")
	if len(parts) != 3 {
		return 0, 0, 0, geoErr(geoDistance, "expects lat, lon, radius, got %q", s)
	}
	if lat, err = parseLat(geoDistance, parts[0]); err != nil {
		return
	}
	if lon, err = parseLon(geoDistance, parts[1]); err != nil {
		return
	}
	radius, err = parseRadius(parts[2])
	return
}

// parseGeoBoundingBoxArgs parses "minLat, minLon, maxLat, maxLon".
func parseGeoBoundingBoxArgs(s string) (minLat, minLon, maxLat, maxLon float64, err error) {
	parts := strings.Split(s, ",")
	if len(parts) != 4 {
		return 0, 0, 0, 0, geoErr(geoBBox, "expects minLat, minLon, maxLat, maxLon, got %q", s)
	}
	if minLat, err = parseLat(geoBBox, parts[0]); err != nil {
		return
	}
	if minLon, err = parseLon(geoBBox, parts[1]); err != nil {
		return
	}
	if maxLat, err = parseLat(geoBBox, parts[2]); err != nil {
		return
	}
	if maxLon, err = parseLon(geoBBox, parts[3]); err != nil {
		return
	}
	if minLat == maxLat || minLon == maxLon {
		err = geoErr(geoBBox, "the box %q has no area", s)
	}
	return
}

// parseGeoPolygonArgs parses "lat lon, lat lon, ..." into at least three distinct vertices.
func parseGeoPolygonArgs(s string) ([]ast.GeoPoint, error) {
	parts := strings.Split(s, ",")
	points := make([]ast.GeoPoint, 0, len(parts))
	distinct := map[ast.GeoPoint]struct{}{}
	for _, p := range parts {
		fields := strings.Fields(p)
		if len(fields) != 2 {
			return nil, geoErr(geoPolygon, "point %q must be 'lat lon'", strings.TrimSpace(p))
		}
		lat, err := parseLat(geoPolygon, fields[0])
		if err != nil {
			return nil, err
		}
		lon, err := parseLon(geoPolygon, fields[1])
		if err != nil {
			return nil, err
		}
		pt := ast.GeoPoint{Lat: lat, Lon: lon}
		if len(points) > 0 && points[len(points)-1] == pt {
			return nil, geoErr(geoPolygon, "repeats the point %q", strings.TrimSpace(p))
		}
		points = append(points, pt)
		distinct[pt] = struct{}{}
	}
	if len(distinct) < 3 {
		return nil, geoErr(geoPolygon, "needs at least 3 distinct points, got %q", s)
	}
	return points, nil
}
