package osu_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/opencloud-eu/opencloud/services/search/internal/opensearchtest"
	"github.com/opencloud-eu/opencloud/services/search/pkg/opensearch/internal/osu"
)

func TestTermQuery(t *testing.T) {
	tests := []opensearchtest.TableTest[osu.Builder, map[string]any]{
		{
			Name: "empty",
			Got:  osu.NewTermQuery[string]("empty"),
			Want: nil,
		},
		{
			Name: "no params",
			Got:  osu.NewTermQuery[bool]("deleted").Value(false),
			Want: map[string]any{
				"term": map[string]any{
					"deleted": map[string]any{
						"value": false,
					},
				},
			},
		},
		{
			Name: "zero",
			Got:  osu.NewTermQuery[float64]("size").Value(0),
			Want: map[string]any{
				"term": map[string]any{
					"size": map[string]any{
						"value": 0,
					},
				},
			},
		},
		{
			Name: "empty text",
			Got:  osu.NewTermQuery[string]("tag").Value(""),
			Want: map[string]any{
				"term": map[string]any{
					"tag": map[string]any{
						"value": "",
					},
				},
			},
		},
		{
			Name: "with params",
			Got: osu.NewTermQuery[bool]("deleted").Params(&osu.TermQueryParams{
				Boost:           1.0,
				CaseInsensitive: true,
				Name:            "is-deleted",
			}).Value(true),
			Want: map[string]any{
				"term": map[string]any{
					"deleted": map[string]any{
						"value":            true,
						"boost":            1.0,
						"case_insensitive": true,
						"_name":            "is-deleted",
					},
				},
			},
		},
	}

	for _, test := range tests {
		t.Run(test.Name, func(t *testing.T) {
			assert.JSONEq(t, opensearchtest.JSONMustMarshal(t, test.Want), opensearchtest.JSONMustMarshal(t, test.Got))
		})
	}
}
