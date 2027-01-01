package aiying

import (
	"encoding/base32"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"

	"dev.09a.aiying/internal/resources"
)

func TestParseMagnetFingerprintAndOrder(t *testing.T) {
	hash := "0123456789abcdef0123456789abcdef01234567"
	raw, _ := hex.DecodeString(hash)
	alternate := base32.StdEncoding.EncodeToString(raw)
	first := "磁力示例 S01E13 magnet:?xt=urn:btih:" + hash + "&dn=Demo\n"
	message := Message{
		Text: first + "磁力示例 S01E13 https://115.com/s/example\n" +
			"磁力示例 S01E13 magnet:?xt=urn:btih:" + alternate + "\n" +
			"磁力示例 S02E13 magnet:?xt=urn:btih:" + hash + "\n" +
			"磁力示例 S01E13 TMDB:42 TMDB:5 magnet:?xt=urn:btih:" + hash + "\n" +
			"磁力示例 S01E13 magnet:?xt=urn:btih:" + hash + "&xt=urn:btih:" + strings.Repeat("0", 40),
		Entities: []Entity{{Label: "磁力示例 S01E13", URL: "https://115.com/s/entity", Offset: len(first)}},
	}
	q := resources.Query{Title: "磁力示例", TMDBID: 42, Season: 1, MediaType: "tv", Episodes: []int{13}}
	rows := Parse(message, q, false, true)
	if len(rows) != 4 || rows[0].URL != strings.Fields(first)[2] || rows[1].URL != "https://115.com/s/entity" ||
		rows[0].Fingerprint() != "magnet:"+hash || rows[0].Fingerprint() != rows[3].Fingerprint() {
		t.Fatalf("%+v", rows)
	}
	if rows := Parse(message, q, false, false); len(rows) != 2 {
		t.Fatalf("%+v", rows)
	}
	if reason := quotaNoticeReason("请求次数已用尽，等待刷新！ " + rows[0].URL); reason != "" {
		t.Fatal(reason)
	}
}

func TestParseFullTVNoTitleAndMultiLineED2K(t *testing.T) {
	hash := "fedcba9876543210fedcba9876543210fedcba98"
	ed2k1 := "ed2k://|file|Three.Body.S01E01.1080p.mkv|1073741824|0123456789abcdef0123456789abcdef|/"
	ed2k2 := "ed2k://|file|Three.Body.S01E02.1080p.mkv|2147483648|fedcba9876543210fedcba9876543210|/"
	msg := Message{
		Text: "三体 S01 全30集 4K 杜比视界 45.2GB https://115cdn.com/s/s1pack?password=ab12\n" +
			"三体 S01-S02 合集 2160p HDR https://115.com/s/multipack\n" +
			"提取码：cd34\n" +
			"三体 S01E08 1080p https://anxia.com/s/ep08\n" +
			"三体 更至14集 WEB-DL 中字 https://115.com/s/ongoing14\n" +
			"三体 S01 电驴合集\n" +
			ed2k1 + "\n" +
			ed2k2 + "\n" +
			"三体 全集 4K magnet:?xt=urn:btih:" + hash + "&dn=Three.Body.4K\n" +
			"[电影] 三体电影版 4K https://115.com/s/movie-skip\n" +
			"三体 TMDB:99999 S01 全集 https://115.com/s/conflict-tmdb\n",
	}

	q := resources.Query{MediaType: "tv", TMDBID: 108545}
	rows := Parse(msg, q, true, true)
	if len(rows) != 6 {
		t.Fatalf("expected 6 full-TV candidates (movie & conflict TMDB filtered), got %d: %+v", len(rows), rows)
	}

	if rows[0].Kind != "115" || rows[0].Season != 1 || rows[0].Through != 30 || rows[0].Password != "ab12" {
		t.Fatalf("row 0 unexpected: %+v", rows[0])
	}
	if rows[1].Kind != "115" || rows[1].Season != 0 || rows[1].Password != "cd34" {
		t.Fatalf("row 1 multi-season pack unexpected: %+v", rows[1])
	}
	if rows[2].Kind != "115" || rows[2].Season != 1 || !reflect.DeepEqual(rows[2].Episodes, []int{8}) {
		t.Fatalf("row 2 single episode unexpected: %+v", rows[2])
	}
	if rows[3].Kind != "115" || rows[3].Through != 14 {
		t.Fatalf("row 3 ongoing unexpected: %+v", rows[3])
	}
	if rows[4].Kind != "ed2k" || !strings.Contains(rows[4].URL, "\n") || rows[4].Season != 1 ||
		!reflect.DeepEqual(rows[4].Episodes, []int{1, 2}) || rows[4].Size != "3.00 GB" || !strings.HasPrefix(rows[4].Fingerprint(), "ed2k-batch:") {
		t.Fatalf("row 4 merged ed2k unexpected: %+v", rows[4])
	}
	if rows[5].Kind != "magnet" || rows[5].Fingerprint() != "magnet:"+hash {
		t.Fatalf("row 5 magnet pack unexpected: %+v", rows[5])
	}

	// Disabling magnet excludes magnet pack cleanly.
	noMagnet := Parse(msg, q, true, false)
	if len(noMagnet) != 5 {
		t.Fatalf("expected 5 candidates with enableMagnet=false, got %d", len(noMagnet))
	}
}

func TestParseMovieNoTitleFiltersTVAndConflictTMDB(t *testing.T) {
	hash := "1111111111111111111111111111111111111111"
	msg := Message{
		Text: "沙丘2 2160p REMUX Atmos 65GB https://115.com/s/dune2\n" +
			"magnet:?xt=urn:btih:" + hash + "&dn=Dune.Part.Two.2024.2160p\n" +
			"[电视剧] 沙丘：预言 4K https://115.com/s/tv-skip\n" +
			"沙丘 S01E01 1080p https://115.com/s/ep-skip\n" +
			"沙丘2 TMDB:12345 4K https://115.com/s/wrong-tmdb\n",
	}
	q := resources.Query{MediaType: "movie", TMDBID: 693134}
	rows := Parse(msg, q, true, true)
	if len(rows) != 2 {
		t.Fatalf("expected 2 movie candidates, got %d: %+v", len(rows), rows)
	}
	if rows[0].Kind != "115" || rows[1].Kind != "magnet" || rows[1].Title != "Dune.Part.Two.2024.2160p" {
		t.Fatalf("unexpected movie candidates: %+v", rows)
	}
}

func TestParseUnifiedMediaTypeConflictTMDBAndPasscodeConsumption(t *testing.T) {
	// 1. [电影] ED2K must NOT leak into full-TV search; conflicting trailing TMDB ID excluded even with Title set.
	ed2kMovie := "ed2k://|file|Dune.2024.2160p.mkv|1073741824|0123456789abcdef0123456789abcdef|/"
	msgTV := Message{
		Text: "[电影] 沙丘2 2160p\n" + ed2kMovie + "\n" +
			"三体 S01 全集 4K https://115.com/s/validtv\n" +
			"三体 S01 全集 4K https://115.com/s/conflicttv TMDB:99999\n",
	}
	tvRows := Parse(msgTV, resources.Query{Title: "三体", MediaType: "tv", TMDBID: 108545}, true, true)
	if len(tvRows) != 1 || tvRows[0].URL != "https://115.com/s/validtv" {
		t.Fatalf("expected only validtv, got %+v", tvRows)
	}
	tvNoTitle := Parse(msgTV, resources.Query{MediaType: "tv", TMDBID: 108545}, true, true)
	if len(tvNoTitle) != 1 || tvNoTitle[0].URL != "https://115.com/s/validtv" {
		t.Fatalf("[电影] ED2K or conflicting TMDB leaked into TV search: %+v", tvNoTitle)
	}

	// 2. Movie search rejects TV series markers (全30集, 更至14集, 更新至10集, 全集, 第2季).
	msgMovie := Message{
		Text: "沙丘2 2160p REMUX https://115.com/s/realmovie\n" +
			"沙丘 全30集 4K https://115.com/s/skip1\n" +
			"沙丘 更至14集 4K https://115.com/s/skip2\n" +
			"沙丘 更新至10集 4K https://115.com/s/skip3\n" +
			"沙丘 全集 4K https://115.com/s/skip4\n" +
			"沙丘 第2季 4K https://115.com/s/skip5\n",
	}
	movieRows := Parse(msgMovie, resources.Query{MediaType: "movie", TMDBID: 693134}, true, true)
	if len(movieRows) != 1 || movieRows[0].URL != "https://115.com/s/realmovie" {
		t.Fatalf("TV series items leaked into movie search: %+v", movieRows)
	}

	// 3. Passcode consumption: unified charset (_ / - and >12 chars), Telegram hidden entity next-line passcode,
	//    and consumed passcode line NEVER reused as title or password for following bare link.
	entityText := "三体 S01 4K\n提取码：ab_1-234567890\nhttps://115.com/s/barelink\n"
	msgPass := Message{
		Text: entityText,
		Entities: []Entity{
			{Label: "三体 S01 4K", URL: "https://115cdn.com/s/hidden1", Offset: 0},
		},
	}
	passRows := Parse(msgPass, resources.Query{MediaType: "tv", TMDBID: 108545}, true, true)
	if len(passRows) != 2 {
		t.Fatalf("expected 2 links, got %d: %+v", len(passRows), passRows)
	}
	if passRows[0].URL != "https://115cdn.com/s/hidden1" || passRows[0].Password != "ab_1-234567890" {
		t.Fatalf("hidden entity did not receive next-line unified passcode: %+v", passRows[0])
	}
	if passRows[1].URL != "https://115.com/s/barelink" || passRows[1].Password != "" || strings.Contains(passRows[1].Title, "提取码") {
		t.Fatalf("consumed passcode line leaked into subsequent bare link: %+v", passRows[1])
	}

	// 4. CleanDisplayTitle strips embedded passcode snippets cleanly.
	if got := CleanDisplayTitle("三体 S01 4K (提取码: ab_12) 杜比视界"); got != "三体 S01 4K 杜比视界" {
		t.Fatalf("CleanDisplayTitle unexpected: %q", got)
	}
}
