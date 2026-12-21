package content

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/google/go-tika/tika"
	"github.com/opencloud-eu/reva/v2/pkg/rgrpc/todo/pool"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/search/pkg/config"
)

// Tika is used to extract content from a resource,
// it uses apache tika to retrieve all the data.
type Tika struct {
	*Basic
	Retriever
	tika                       *tika.Client
	tikaURL                    string
	ContentExtractionSizeLimit uint64
	ContentExtractionTextLimit uint64
	CleanStopWords             bool
}

// NewTikaExtractor creates a new Tika instance.
func NewTikaExtractor(gatewaySelector pool.Selectable[gateway.GatewayAPIClient], logger log.Logger, cfg *config.Config) (*Tika, error) {
	basic, err := NewBasicExtractor(logger)
	if err != nil {
		return nil, err
	}

	tk := tika.NewClient(nil, cfg.Extractor.Tika.TikaURL)
	tkv, err := tk.Version(context.Background())
	if err != nil {
		return nil, err
	}
	logger.Info().Msgf("Tika version: %s", tkv)

	return &Tika{
		Basic:                      basic,
		Retriever:                  newCS3Retriever(gatewaySelector, logger, cfg.Extractor.CS3AllowInsecure),
		tika:                       tika.NewClient(nil, cfg.Extractor.Tika.TikaURL),
		tikaURL:                    cfg.Extractor.Tika.TikaURL,
		ContentExtractionSizeLimit: cfg.ContentExtractionSizeLimit,
		ContentExtractionTextLimit: cfg.ContentExtractionTextLimit,
		CleanStopWords:             cfg.Extractor.Tika.CleanStopWords,
	}, nil
}

// Extract loads a resource from its underlying storage, passes it to tika and processes the result into a Document.
func (t Tika) Extract(ctx context.Context, ri *provider.ResourceInfo) (Document, error) {
	doc, err := t.Basic.Extract(ctx, ri)
	if err != nil {
		return doc, err
	}

	if ri.Size == 0 {
		return doc, nil
	}

	if ri.Type != provider.ResourceType_RESOURCE_TYPE_FILE {
		return doc, nil
	}

	if ri.Size > t.ContentExtractionSizeLimit {
		t.logger.Info().Interface("ResourceID", ri.Id).Str("Name", ri.Name).Msg("file exceeds content extraction size limit. skipping.")
		return doc, nil
	}

	data, err := t.Retrieve(ctx, ri.Id)
	if err != nil {
		return doc, err
	}
	defer data.Close()

	metas, err := t.tika.MetaRecursive(ctx, data)
	if err != nil {
		return doc, err
	}
	if len(metas) == 0 {
		return doc, nil
	}

	for _, meta := range metas {
		title, err := getFirstValue(meta, "dc:title")
		if err != nil {
			title, err = getFirstValue(meta, "title")
		}
		if err == nil {
			doc.Title = strings.TrimSpace(fmt.Sprintf("%s %s", doc.Title, title))
		}

		if content, err := getFirstValue(meta,
			"tk:content",     // tika 4
			"X-TIKA:content", // tika 3 legacy
		); err == nil {
			doc.Content = strings.TrimSpace(fmt.Sprintf("%s %s", doc.Content, content))
		}
	}

	// the file size limit does not bound the text, tika can turn a few
	// megabytes of binary it takes for text into many more, and indexing costs
	// a multiple of the text in memory
	if limit := t.ContentExtractionTextLimit; limit > 0 && uint64(len(doc.Content)) > limit {
		t.logger.Info().Interface("ResourceID", ri.GetId()).Str("Name", ri.GetName()).Int("textSize", len(doc.Content)).Uint64("limit", limit).Msg("extracted text exceeds the text limit. indexing only the beginning.")
		doc.Content = truncateText(doc.Content, int(limit))
	}

	// facets describe the file itself, not its embedded parts (cover art, clips)
	m0 := metas[0]
	doc.Location = t.getLocation(m0)
	doc.Image = t.getImage(m0)
	doc.Photo = t.getPhoto(m0)
	doc.Audio = t.getAudio(m0)
	doc.LivePhoto = t.getLivePhoto(m0)
	doc.Video = t.getVideo(m0)

	// a motion photo is the file's own xmp plus the video tika extracted from
	// it; the xmp alone proves nothing, a share can strip the appended clip
	if i := slices.IndexFunc(metas[1:], isVideo); i >= 0 {
		doc.MotionPhoto = t.getMotionPhoto(m0, metas[i+1])
	}

	if langCode := t.detectLanguage(ctx, doc.Content); langCode != "" && t.CleanStopWords {
		doc.Content = CleanString(doc.Content, langCode)
	}

	return doc, nil
}

// detectLanguage asks tika for the language of content. Tika 4 moved the
// endpoint from /language/string to /language, so try the new path first and
// fall back for an older tika.
func (t Tika) detectLanguage(ctx context.Context, content string) string {
	for _, path := range []string{"/language", "/language/string"} {
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, t.tikaURL+path, strings.NewReader(content))
		if err != nil {
			return ""
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return ""
		}
		lang, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if err == nil && res.StatusCode == http.StatusOK && len(lang) > 0 {
			return string(lang)
		}
	}
	return ""
}

// truncateText cuts s to at most n bytes without splitting a character, and
// before the last word if that starts close to the cut
func truncateText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	next, _ := utf8.DecodeRuneInString(s[n:])
	s = s[:n]
	if unicode.IsSpace(next) {
		return strings.TrimRightFunc(s, unicode.IsSpace)
	}
	// a longer stretch without a space is no word worth keeping whole
	const maxWordBytes = 100
	if i := strings.LastIndexFunc(s, unicode.IsSpace); i >= 0 && len(s)-i <= maxWordBytes {
		s = s[:i]
	}
	return strings.TrimRightFunc(s, unicode.IsSpace)
}
