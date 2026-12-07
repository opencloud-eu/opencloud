package content

import (
	"math"
	"strconv"
	"time"

	libregraph "github.com/opencloud-eu/libre-graph-api-go"
)

func (t Tika) getPhoto(meta map[string][]string) *libregraph.Photo {
	var photo *libregraph.Photo
	initPhoto := func() {
		if photo == nil {
			photo = libregraph.NewPhoto()
		}
	}

	if v, err := getFirstValue(meta, "tiff:Make"); err == nil {
		initPhoto()
		photo.SetCameraMake(v)
	}

	if v, err := getFirstValue(meta, "tiff:Model"); err == nil {
		initPhoto()
		photo.SetCameraModel(v)
	}

	if v, err := getFirstValue(meta, "exif:FNumber"); err == nil {
		if i, err := strconv.ParseFloat(v, 64); err == nil {
			initPhoto()
			photo.SetFNumber(i)
		}
	}

	if v, err := getFirstValue(meta, "exif:FocalLength"); err == nil {
		if i, err := strconv.ParseFloat(v, 64); err == nil {
			initPhoto()
			photo.SetFocalLength(i)
		}
	}

	if v, err := getFirstValue(meta, "exif:IsoSpeedRatings"); err == nil {
		if i, err := strconv.ParseInt(v, 0, 32); err == nil {
			initPhoto()
			photo.SetIso(int32(i))
		}
	}

	if v, err := getFirstValue(meta, "tiff:Orientation"); err == nil {
		if i, err := strconv.ParseInt(v, 0, 32); err == nil {
			initPhoto()
			photo.SetOrientation(int32(i))
		}
	}

	if t, ok := exifTakenTime(meta); ok {
		initPhoto()
		photo.SetTakenDateTime(t)
	} else if t, ok := videoCreationTime(meta); ok {
		// a video has no exif. As in MS Graph its photo facet carries the
		// creation time of the container, which unlike the exif time of a
		// photo is in UTC.
		initPhoto()
		photo.SetTakenDateTime(t)
	}

	if v, err := getFirstValue(meta, "exif:ExposureTime"); err == nil {
		if i, err := strconv.ParseFloat(v, 64); err == nil {
			if d := math.Round(1 / i); !math.IsNaN(d) && !math.IsInf(d, 0) && d > 0 {
				initPhoto()
				photo.SetExposureNumerator(1)
				photo.SetExposureDenominator(d)
			}
		}
	}

	return photo
}

// exifTakenTime returns the time the camera recorded for a photo. It is local
// time without a time zone and is kept as it reads.
func exifTakenTime(meta map[string][]string) (time.Time, bool) {
	v, err := getFirstValue(meta, "exif:DateTimeOriginal")
	if err != nil {
		return time.Time{}, false
	}
	t, err := time.Parse("2006-01-02T15:04:05", v)
	return t, err == nil
}

// mp4Epoch is what an mp4 or quicktime container counts its creation time
// from. Tika reports it for a file that has no creation time set.
var mp4Epoch = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)

// videoCreationTime returns the creation time of a video container.
func videoCreationTime(meta map[string][]string) (time.Time, bool) {
	if !isVideo(meta) {
		return time.Time{}, false
	}
	v, err := getFirstValue(meta, "dcterms:created")
	if err != nil {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil || !t.After(mp4Epoch) {
		return time.Time{}, false
	}
	return t.UTC(), true
}
