package kql_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/pkg/ast"
	"github.com/opencloud-eu/opencloud/pkg/kql"
)

// firstNode parses q and returns its single restriction node.
func firstNode(q string) (ast.Node, error) {
	a, err := kql.Builder{}.Build(q)
	if err != nil {
		return nil, err
	}
	Expect(a.Nodes).To(HaveLen(1))
	return a.Nodes[0], nil
}

var _ = Describe("geo KQL predicates", func() {
	It("parses geo.distance into a GeoDistanceNode", func() {
		n, err := firstNode("location:geo.distance(48.2082, 16.3738, 5km)")
		Expect(err).ToNot(HaveOccurred())
		Expect(n).To(BeAssignableToTypeOf(&ast.GeoDistanceNode{}))
		d := n.(*ast.GeoDistanceNode)
		Expect(d.Key).To(Equal("location"))
		Expect(d.Lat).To(Equal(48.2082))
		Expect(d.Lon).To(Equal(16.3738))
		Expect(d.Radius).To(Equal(5000.0))
	})

	DescribeTable("normalises the radius unit to meters",
		func(radius string, meters float64) {
			n, err := firstNode("location:geo.distance(1, 2, " + radius + ")")
			Expect(err).ToNot(HaveOccurred())
			Expect(n.(*ast.GeoDistanceNode).Radius).To(Equal(meters))
		},
		Entry("kilometers", "5km", 5000.0),
		Entry("meters", "500m", 500.0),
		Entry("miles", "3mi", 3*1609.344),
		Entry("fractional km", "1.5km", 1500.0),
	)

	It("parses geo.bbox into a GeoBoundingBoxNode", func() {
		n, err := firstNode("location:geo.bbox(47.9, 16.1, 48.3, 16.5)")
		Expect(err).ToNot(HaveOccurred())
		Expect(n).To(Equal(&ast.GeoBoundingBoxNode{
			Base:   n.(*ast.GeoBoundingBoxNode).Base,
			Key:    "location",
			MinLat: 47.9, MinLon: 16.1, MaxLat: 48.3, MaxLon: 16.5,
		}))
	})

	It("normalises inverted latitude order but keeps longitude order", func() {
		// minLat (48.3) > maxLat (47.9) on input; longitude kept as given.
		n, err := firstNode("location:geo.bbox(48.3, 16.1, 47.9, 16.5)")
		Expect(err).ToNot(HaveOccurred())
		b := n.(*ast.GeoBoundingBoxNode)
		Expect(b.MinLat).To(Equal(47.9))
		Expect(b.MaxLat).To(Equal(48.3))
		Expect(b.MinLon).To(Equal(16.1))
		Expect(b.MaxLon).To(Equal(16.5))
	})

	It("parses geo.polygon into a GeoPolygonNode with its vertices", func() {
		n, err := firstNode("location:geo.polygon(48.3 16.1, 48.3 16.5, 47.9 16.5)")
		Expect(err).ToNot(HaveOccurred())
		Expect(n).To(BeAssignableToTypeOf(&ast.GeoPolygonNode{}))
		p := n.(*ast.GeoPolygonNode)
		Expect(p.Key).To(Equal("location"))
		Expect(p.Points).To(Equal([]ast.GeoPoint{
			{Lat: 48.3, Lon: 16.1}, {Lat: 48.3, Lon: 16.5}, {Lat: 47.9, Lon: 16.5},
		}))
	})

	It("parses a predicate without a field into a node without a key", func() {
		n, err := firstNode("geo.distance(48.2082, 16.3738, 5km)")
		Expect(err).ToNot(HaveOccurred())
		Expect(n.(*ast.GeoDistanceNode).Key).To(BeEmpty())
	})

	It("lets a keyed group hold predicates without a field", func() {
		n, err := firstNode("location:(geo.distance(48.2082, 16.3738, 5km) OR geo.bbox(47.9, 16.1, 48.3, 16.5))")
		Expect(err).ToNot(HaveOccurred())
		g := n.(*ast.GroupNode)
		Expect(g.Key).To(Equal("location"))
		Expect(g.Nodes).To(HaveLen(3))
		Expect(g.Nodes[0]).To(BeAssignableToTypeOf(&ast.GeoDistanceNode{}))
		Expect(g.Nodes[1].(*ast.OperatorNode).Value).To(Equal(kql.BoolOR))
		Expect(g.Nodes[2]).To(BeAssignableToTypeOf(&ast.GeoBoundingBoxNode{}))
	})

	It("checks the arguments of a predicate without a field too", func() {
		_, err := kql.Builder{}.Build("location:(geo.distance(95, 16.37, 5km))")
		Expect(err).To(MatchError("geo.distance: latitude 95 is outside -90..90"))
	})

	It("composes a geo predicate with a plain restriction", func() {
		a, err := kql.Builder{}.Build("mediatype:audio AND location:geo.bbox(47.9, 16.1, 48.3, 16.5)")
		Expect(err).ToNot(HaveOccurred())
		Expect(a.Nodes).To(HaveLen(3)) // string, operator, geo
		Expect(a.Nodes[2]).To(BeAssignableToTypeOf(&ast.GeoBoundingBoxNode{}))
	})

	DescribeTable("rejects malformed geo predicates with a message naming the problem",
		func(q, message string) {
			_, err := kql.Builder{}.Build(q)
			Expect(err).To(MatchError(message))
			Expect(kql.IsValidationError(err)).To(BeTrue())
		},
		Entry("distance without a unit", "location:geo.distance(1, 2, 5)", `geo.distance: radius "5" needs a unit (km, m, mi)`),
		Entry("distance with too few args", "location:geo.distance(1, 2)", `geo.distance: expects lat, lon, radius, got "1, 2"`),
		Entry("distance with a non-numeric coord", "location:geo.distance(x, 2, 5km)", `geo.distance: "x" is not a number`),
		Entry("distance with a NaN coord", "location:geo.distance(NaN, 2, 5km)", `geo.distance: "NaN" is not a number`),
		Entry("distance with an infinite coord", "location:geo.distance(1, Inf, 5km)", `geo.distance: "Inf" is not a number`),
		Entry("latitude out of range", "location:geo.distance(95, 16.37, 5km)", `geo.distance: latitude 95 is outside -90..90`),
		Entry("longitude out of range", "location:geo.distance(48.2, 196.37, 5km)", `geo.distance: longitude 196.37 is outside -180..180`),
		Entry("negative radius", "location:geo.distance(1, 2, -5km)", `geo.distance: radius "-5km" must be greater than zero`),
		Entry("zero radius", "location:geo.distance(1, 2, 0km)", `geo.distance: radius "0km" must be greater than zero`),
		Entry("bbox with too few args", "location:geo.bbox(1, 2, 3)", `geo.bbox: expects minLat, minLon, maxLat, maxLon, got "1, 2, 3"`),
		Entry("bbox latitude out of range", "location:geo.bbox(1, 2, 91, 4)", `geo.bbox: latitude 91 is outside -90..90`),
		Entry("bbox without height", "location:geo.bbox(1, 2, 1, 4)", `geo.bbox: the box "1, 2, 1, 4" has no area`),
		Entry("bbox without width", "location:geo.bbox(1, 2, 3, 2)", `geo.bbox: the box "1, 2, 3, 2" has no area`),
		Entry("polygon with fewer than three points", "location:geo.polygon(1 2, 3 4)", `geo.polygon: needs at least 3 distinct points, got "1 2, 3 4"`),
		Entry("polygon closing on its second point", "location:geo.polygon(1 2, 3 4, 1 2)", `geo.polygon: needs at least 3 distinct points, got "1 2, 3 4, 1 2"`),
		Entry("polygon repeating a point", "location:geo.polygon(1 2, 1 2, 3 4, 5 6)", `geo.polygon: repeats the point "1 2"`),
		Entry("polygon point without a lon", "location:geo.polygon(1, 2, 3)", `geo.polygon: point "1" must be 'lat lon'`),
		Entry("polygon longitude out of range", "location:geo.polygon(1 2, 3 181, 5 6)", `geo.polygon: longitude 181 is outside -180..180`),
	)
})
