package osu_test

import (
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/services/search/pkg/opensearch/internal/osu"
)

var _ = Describe("GeoCellQuery", func() {
	halfLatStep := 180 / math.Exp2(33)
	halfLonStep := 360 / math.Exp2(33)

	box := func(top, bottom, left, right float64) map[string]any {
		return map[string]any{"geo_bounding_box": map[string]any{"location_geopoint": map[string]any{
			"top_left":     map[string]any{"lat": top, "lon": left},
			"bottom_right": map[string]any{"lat": bottom, "lon": right},
		}}}
	}

	It("pulls the north and east edges of a cell in by half a step", func() {
		q := osu.NewGeoCellQuery("location_geopoint", 57.6123046875, 57.65625, 10.37109375, 10.4150390625)

		Expect(q.Map()).To(Equal(box(57.65625-halfLatStep, 57.6123046875, 10.37109375, 10.4150390625-halfLonStep)))
	})

	It("keeps the edges of the last cell at 90 and 180", func() {
		q := osu.NewGeoCellQuery("location_geopoint", 45, 90, 135, 180)

		Expect(q.Map()).To(Equal(box(90, 45, 135, 180)))
	})

	It("marshals to the same query", func() {
		q := osu.NewGeoCellQuery("location_geopoint", 45, 90, 135, 180)

		Expect(q.MarshalJSON()).To(MatchJSON(`{"geo_bounding_box": {"location_geopoint": {
			"top_left": {"lat": 90, "lon": 135}, "bottom_right": {"lat": 45, "lon": 180}}}}`))
	})
})
