package parity

import (
	searchMessage "github.com/opencloud-eu/opencloud/protogen/gen/opencloud/messages/search/v0"
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

func subtreeGroup() queryGroup {
	below := func(path string) *searchMessage.Reference {
		return &searchMessage.Reference{
			ResourceId: &searchMessage.ResourceID{StorageId: "1", SpaceId: "1", OpaqueId: "1"},
			Path:       path,
		}
	}

	return queryGroup{
		name: "subtree",
		fixtures: []search.Resource{
			fixtureDoc("inside.mp3", withPath("./Music/Albums/Hellsongs/Lounge/inside.mp3")),
			fixtureDoc("spaced.mp3", withPath("./Music/Albums/Hellsongs/Minor Misdemeanors/spaced.mp3")),
			fixtureDoc("longer-name.mp3", withPath("./Music/Albums/HellsongsX/longer-name.mp3")),
			fixtureDoc("longer-words.mp3", withPath("./Music/Albums/Hellsongs Unreleased/longer-words.mp3")),
			fixtureDoc("above.mp3", withPath("./Music/Albums/above.mp3")),
			fixtureDoc("same-name-on-top.mp3", withPath("./Hellsongs/Lounge/same-name-on-top.mp3")),
			fixtureDoc("same-path-elsewhere.mp3", withRoot("2$2!2"), withPath("./Music/Albums/Hellsongs/same-path-elsewhere.mp3")),
		},
		cases: []queryCase{
			{id: 1, query: `*`, ref: below("./Music/Albums/Hellsongs"), want: []string{"inside.mp3", "spaced.mp3"}},
			{id: 2, query: `*`, ref: below("./Music/Albums/Hellsongs/Lounge"), want: []string{"inside.mp3"}},
			{id: 3, query: `*`, ref: below("./Music/Albums/Hellsongs/Minor Misdemeanors"), want: []string{"spaced.mp3"}},
			{id: 4, query: `*`, ref: below("./Music/Albums/Hellsongs/Minor"), want: nil},
			{id: 5, query: `*`, ref: below("./Hellsongs"), want: []string{"same-name-on-top.mp3"}},
			{id: 6, query: `*`, ref: below("./Hellsongs/Lounge"), want: []string{"same-name-on-top.mp3"}},
			{id: 7, query: `*`, ref: below("./Lounge"), want: nil},
			{id: 8, query: `*`, ref: below("./Music/Albums"), want: []string{"inside.mp3", "spaced.mp3", "longer-name.mp3", "longer-words.mp3", "above.mp3"}},
			{id: 9, query: `driveid:"1$1"`, ref: below("./Music/Albums/Hellsongs"), want: []string{"inside.mp3", "spaced.mp3"}},
			{id: 10, query: `driveid:"2$2"`, ref: below("./Music/Albums/Hellsongs"), want: nil},
			{id: 11, query: `driveid:"a0ca6a90-a365-4782-871e-d44447bbc668$a0ca6a90-a365-4782-871e-d44447bbc668!1:1:share"`, want: nil},
		},
	}
}
