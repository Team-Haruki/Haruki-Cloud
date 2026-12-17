package requestbuilder

import (
	"context"
	"strings"
	"testing"
	"time"

	"haruki-cloud/internal/i18n"
	json "haruki-cloud/internal/jsonutil"
	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	renderprovider "haruki-cloud/internal/pjsk/render/provider"
	"haruki-cloud/internal/testutil"
)

func TestBirthdayDateRegionAndPathHelpers(t *testing.T) {
	now := time.Date(2026, time.August, 12, 12, 0, 0, 0, time.UTC)
	next := nextBirthdayTime(renderregion.JP, 8, 11, now)
	{
		testutil.Require(t, !(next.Year() != 2027), "next birthday = %v", next)
		testutil.Require(t, !(next.Location() != birthdayDisplayLocation), "next birthday = %v", next)
	}
	testutil.Require(t, !(birthdayRegionLocation(renderregion.Unknown).String() != "UTC+9"), "unknown region location = %v", birthdayRegionLocation(renderregion.Unknown))
	{
		testutil.RequireArgs(t, !(birthdayRegionName(renderregion.Unknown) != i18n.RegionName("jp").String()), "birthday region names are incorrect")
		testutil.RequireArgs(t, !(birthdayRegionName(renderregion.Value("xx")) != "XX"), "birthday region names are incorrect")
		testutil.RequireArgs(t, !(birthdayRegionName(renderregion.CN) != i18n.RegionName("cn").String()), "birthday region names are incorrect")
	}
	{
		testutil.RequireArgs(t, isBirthdayFifthAnniv(renderregion.JP), "fifth anniversary region classification failed")
		testutil.RequireArgs(t, isBirthdayFifthAnniv(renderregion.EN), "fifth anniversary region classification failed")
	}
	{
		testutil.RequireArgs(t, !(birthdayDaysUntil(now, now.Add(-time.Hour)) != 0), "birthday day countdown failed")
		testutil.RequireArgs(t, !(birthdayDaysUntil(now, now.Add(49*time.Hour)) != 2), "birthday day countdown failed")
	}

	event := buildBirthdayEventTime(now, now.Add(30*time.Second))
	testutil.Require(t, !(event.EndAt != now.Add(30*time.Second).UnixMilli()), "short event end = %d", event.EndAt)

	event = buildBirthdayEventTime(now, now.Add(2*time.Hour))
	testutil.Require(t, !(event.EndAt != now.Add(119*time.Minute).UnixMilli()), "normal event end = %d", event.EndAt)
	root := t.TempDir()
	helper := assets.NewAssetHelper(root, nil)
	{
		got := helper.RelativePath(root + "/static_images/test.png")
		testutil.Require(t, !(got != "static_images/test.png"), "relative asset path = %q", got)
	}
	{

		got := charaIconPath(helper, 999)
		testutil.Require(t, strings.Contains(got, "chr_icon_999.png"), "fallback icon path = %q", got)
	}
	{

		got := birthdayCardImagePath(helper, renderregion.JP, " ")
		testutil.Require(t, !(got != ""), "empty card image path = %q", got)
	}

}

func TestBirthdaySelectionValidationBranches(t *testing.T) {
	selection, err := normalizeBirthdaySelection(nil)
	{
		testutil.Require(t, !(err != nil), "default selection = %#v, %v", selection, err)
		testutil.Require(t, !(selection.UpcomingIndex != 1), "default selection = %#v, %v", selection, err)
	}

	selection, err = normalizeBirthdaySelection(&CommandInput{Query: "2"})
	{
		testutil.Require(t, !(err != nil), "numeric selection = %#v, %v", selection, err)
		testutil.Require(t, !(selection.UpcomingIndex != 2), "numeric selection = %#v, %v", selection, err)
	}
	{

		_, err := normalizeBirthdaySelection(&CommandInput{Query: "0"})
		testutil.RequireArgs(t, !(err == nil), "zero birthday index accepted")
	}

	selection, err = normalizeBirthdaySelection(&CommandInput{Query: " miku "})
	{
		testutil.Require(t, !(err != nil), "query selection = %#v, %v", selection, err)
		testutil.Require(t, !(selection.Query != "miku"), "query selection = %#v, %v", selection, err)
	}

	params, err := json.Marshal(miscBirthdaySelection{Cid: 21, UpcomingIndex: 3, Query: " ignored "})
	testutil.Require(t, !(err != nil), "marshal selection: %v", err)

	selection, err = normalizeBirthdaySelection(&CommandInput{Params: params})
	{
		testutil.Require(t, !(err != nil), "parameter selection = %#v, %v", selection, err)
		testutil.Require(t, !(selection.Cid != 21), "parameter selection = %#v, %v", selection, err)
		testutil.Require(t, !(selection.Query != "ignored"), "parameter selection = %#v, %v", selection, err)
	}

	infos := []birthdayCharacterInfo{{Cid: 1}, {Cid: 2}}
	{
		got, err := selectBirthdayInfo(infos, miscBirthdaySelection{Cid: 2})
		{
			testutil.Require(t, !(err != nil), "CID selection = %#v, %v", got, err)
			testutil.Require(t, !(got.Cid != 2), "CID selection = %#v, %v", got, err)
		}
	}
	{

		_, err := selectBirthdayInfo(infos, miscBirthdaySelection{Cid: 99})
		testutil.RequireArgs(t, !(err == nil), "missing CID selection succeeded")
	}
	{

		_, err := selectBirthdayInfo(infos, miscBirthdaySelection{UpcomingIndex: 3})
		testutil.RequireArgs(t, !(err == nil), "out-of-range upcoming selection succeeded")
	}
	{

		_, err := resolveBirthdayCharacterID(context.Background(), MiscBirthdayDeps{}, renderregion.JP, " ")
		testutil.RequireArgs(t, !(err == nil), "empty character query resolved")
	}
	{

		_, err := resolveBirthdayCharacterID(context.Background(), MiscBirthdayDeps{}, renderregion.JP, "unknown-character")
		{
			testutil.Require(t, !(err == nil), "unconfigured character lookup error = %v", err)
			testutil.Require(t, strings.Contains(testutil.ErrorDetail(err), "service unavailable"), "unconfigured character lookup error = %v", err)
		}
	}
	{

		_, err := lookupBirthdayCharacterIDs(context.Background(), renderprovider.RegionSet{}, renderregion.JP, "miku")
		testutil.RequireArgs(t, !(err == nil), "unconfigured birthday lookup succeeded")
	}

}
