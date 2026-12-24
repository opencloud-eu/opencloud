package parity

import (
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

func booleanGroup() queryGroup {
	return queryGroup{
		name: "boolean",
		fixtures: []search.Resource{
			fixtureDoc("alpha.txt", withTags("red")),
			fixtureDoc("beta.txt", withTags("blue")),
			fixtureDoc("gamma.md", withMime("text/markdown"), withTags("ORANGE", "ANDROID", "NOTES")),
		},
		cases: []queryCase{
			{id: 1, query: `name:"*alpha*" AND name:"*txt*"`, want: []string{"alpha.txt"}},
			{id: 2, query: `name:"*alpha*" OR name:"*beta*"`, want: []string{"alpha.txt", "beta.txt"}},
			{id: 3, query: `name:"*a*" AND NOT name:"*alpha*"`, want: []string{"beta.txt", "gamma.md"}},
			{id: 4, query: `name:"*a*" AND tag:("red")`, want: []string{"alpha.txt"}},
			{id: 5, query: `(name:"*alpha*" OR name:"*beta*") AND mediatype:text/plain`, want: []string{"alpha.txt", "beta.txt"}},
			{id: 6, query: `name:"*a*" AND mediatype:text/markdown`, want: []string{"gamma.md"}},
			// an operator or a word directly in front of a group does not name the group
			{id: 7, query: `name:"*a*" AND NOT(name:"*alpha*")`, want: []string{"beta.txt", "gamma.md"}},
			{id: 8, query: `name:"*a*" AND(tag:red)`, want: []string{"alpha.txt"}},
			{id: 9, query: `name:"*a*" AND (name:"*alpha*" OR(tag:blue))`, want: []string{"alpha.txt", "beta.txt"}},
			{id: 10, query: `alpha.txt(tag:red)`, want: []string{"alpha.txt"}},
			// a keyed group holds several values of one field
			{id: 11, query: `tag:(red OR blue)`, want: []string{"alpha.txt", "beta.txt"}},
			{id: 12, query: `tag:(red blue)`},
			{id: 13, query: `tag:(red NOT blue)`, want: []string{"alpha.txt"}},
			{id: 14, query: `name:(alpha.txt OR beta.txt)`, want: []string{"alpha.txt", "beta.txt"}},
			{id: 15, query: `name:(tag:red)`, wantBadRequest: true},
			// a word that starts with an operator keyword is a word
			{id: 16, query: `tag:(ORANGE)`, want: []string{"gamma.md"}},
			{id: 17, query: `tag:(red OR ANDROID)`, want: []string{"alpha.txt", "gamma.md"}},
			{id: 18, query: `tag:(NOTES)`, want: []string{"gamma.md"}},
			// what follows a negated group counts
			{id: 19, query: `name:"*a*" AND NOT (name:"*alpha*") AND tag:blue`, want: []string{"beta.txt"}},
			{id: 20, query: `NOT (name:"*alpha*") AND tag:blue`, want: []string{"beta.txt"}},
			{id: 21, query: `NOT tag:(red) AND name:"*beta*"`, want: []string{"beta.txt"}},
			// AND binds tighter than OR
			{id: 22, query: `tag:red AND name:"*alpha*" OR tag:blue`, want: []string{"alpha.txt", "beta.txt"}},
			{id: 23, query: `tag:blue OR tag:red AND name:"*alpha*"`, want: []string{"alpha.txt", "beta.txt"}},
			{id: 24, query: `name:"*alpha*" OR NOT tag:blue`, want: []string{"alpha.txt", "gamma.md"}},
			{id: 25, query: `NOT tag:red OR name:"*alpha*"`, want: []string{"alpha.txt", "beta.txt", "gamma.md"}},
			{id: 26, query: `name:"*a*" AND (tag:blue OR NOT name:"*txt*")`, want: []string{"beta.txt", "gamma.md"}},
			// an AND binds to the whole group in front of it
			{id: 27, query: `tag:red OR (tag:blue OR name:"*gamma*") AND name:"*md*"`, want: []string{"alpha.txt", "gamma.md"}},
			// two NOTs cancel each other
			{id: 28, query: `NOT NOT tag:red`, want: []string{"alpha.txt"}},
			{id: 29, query: `name:"*a*" AND NOT NOT tag:blue`, want: []string{"beta.txt"}},
			{id: 30, query: `tag:red OR NOT NOT tag:blue`, want: []string{"alpha.txt", "beta.txt"}},
		},
	}
}
