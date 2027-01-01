package aiying

import (
	"encoding/base32"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"

	"dev.09a.aiying/internal/resources"
	tg "github.com/amarnathcjd/gogram/telegram"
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

func TestParseMultiLineEntityBlockContextAndSameLinePasscodes(t *testing.T) {
	// 1. Multi-line TextURL entity (spanning 2 lines + tail on end line + next-line passcode) must NOT panic!
	multiLabel := "三体 (2023)\nS01 4K 杜比视界"
	multiText := multiLabel + " 45.2GB\n提取码：ml_99\n"
	multiMsg := Message{
		Text: multiText,
		Entities: []Entity{
			{Label: multiLabel, URL: "https://115cdn.com/s/multiline", Offset: 0},
		},
	}
	multiRows := Parse(multiMsg, resources.Query{MediaType: "tv", TMDBID: 108545}, true, true)
	if len(multiRows) != 1 || multiRows[0].Password != "ml_99" || multiRows[0].Size != "45.2GB" {
		t.Fatalf("multi-line TextURL entity failed: %+v", multiRows)
	}

	// 2. Block context retention: [电影] or conflicting TMDB heading above TWO bare ED2K links rejects BOTH!
	ed2kA := "ed2k://|file|Dune.CD1.2160p.mkv|1073741824|0123456789abcdef0123456789abcdef|/"
	ed2kB := "ed2k://|file|Dune.CD2.2160p.mkv|1073741824|fedcba9876543210fedcba9876543210|/"
	blockMovieMsg := Message{
		Text: "[电影] 沙丘2 2160p\n" + ed2kA + "\n" + ed2kB + "\n",
	}
	if rows := Parse(blockMovieMsg, resources.Query{MediaType: "tv", TMDBID: 108545}, true, true); len(rows) != 0 {
		t.Fatalf("second bare ED2K under [电影] leaked into TV search: %+v", rows)
	}

	blockConflictTMDB := Message{
		Text: "三体 TMDB:99999\n" + ed2kA + "\n" + ed2kB + "\n",
	}
	if rows := Parse(blockConflictTMDB, resources.Query{MediaType: "tv", TMDBID: 108545}, true, true); len(rows) != 0 {
		t.Fatalf("second bare ED2K under conflicting TMDB leaked: %+v", rows)
	}

	// 3. Hidden entity with [电影] prefix on same line AND labeled magnet whose dn= has [电影] / conflicting TMDB.
	hash := "2222222222222222222222222222222222222222"
	prefixText := "[电影] 三体电影版 4K"
	entityStart := len("[电影] ")
	prefixMsg := Message{
		Text: prefixText + "\n" +
			"三体 4K magnet:?xt=urn:btih:" + hash + "&dn=%5B%E7%94%B5%E5%BD%B1%5D+Three+Body\n" +
			"三体 S01 4K magnet:?xt=urn:btih:" + hash + "&dn=Show+TMDB%3A99999\n",
		Entities: []Entity{
			{Label: "三体电影版 4K", URL: "https://115.com/s/entmovie", Offset: entityStart},
		},
	}
	if rows := Parse(prefixMsg, resources.Query{MediaType: "tv", TMDBID: 108545}, true, true); len(rows) != 0 {
		t.Fatalf("prefixed [电影] entity or conflicting magnet dn leaked: %+v", rows)
	}

	// 4. Same-line two links: passcode after link 1 belongs ONLY to link 1, never stolen by link 2.
	sameLineMsg := Message{
		Text: "三体 S01 4K https://115.com/s/first115 提取码：aa11 三体 S02 4K https://115.com/s/second115\n",
	}
	sameRows := Parse(sameLineMsg, resources.Query{MediaType: "tv", TMDBID: 108545}, true, true)
	if len(sameRows) != 2 || sameRows[0].Password != "aa11" || sameRows[1].Password != "" || strings.Contains(sameRows[1].Title, "提取码") {
		t.Fatalf("same-line passcode leaked into second link: %+v", sameRows)
	}

	// 5. Next line containing a new title + passcode is NOT swallowed by previous 115 link.
	nextTitleMsg := Message{
		Text: "三体 S01 4K https://115.com/s/s1only\n" +
			"三体 S02 4K 提取码：bb22\n" +
			"https://115.com/s/s2next\n",
	}
	nextRows := Parse(nextTitleMsg, resources.Query{MediaType: "tv", TMDBID: 108545}, true, true)
	if len(nextRows) != 2 || nextRows[0].Password != "" || nextRows[1].Password != "bb22" {
		t.Fatalf("next line with new title+passcode was wrongly swallowed by first link: %+v", nextRows)
	}

	// 6. Passcode resembling TV tag (提取码：s1e2) is stripped BEFORE classification so movie is NOT rejected!
	moviePassMsg := Message{
		Text: "沙丘2 2160p https://115.com/s/dunepass 提取码：s1e2\n",
	}
	moviePassRows := Parse(moviePassMsg, resources.Query{MediaType: "movie", TMDBID: 693134}, true, true)
	if len(moviePassRows) != 1 || moviePassRows[0].Password != "s1e2" || strings.Contains(moviePassRows[0].Title, "s1e2") {
		t.Fatalf("passcode s1e2 polluted movie classification or title: %+v", moviePassRows)
	}
}

func TestParseInlineED2KBlockHeadingAndSameLineEntities(t *testing.T) {
	ed2kA := "ed2k://|file|Clip.Part1.1080p.mkv|1073741824|0123456789abcdef0123456789abcdef|/"
	ed2kB := "ed2k://|file|Clip.Part2.1080p.mkv|1073741824|fedcba9876543210fedcba9876543210|/"
	ed2kE1 := "ed2k://|file|Show.S01E01.1080p.mkv|1073741824|11111111111111111111111111111111|/"
	ed2kE2 := "ed2k://|file|Show.S01E02.1080p.mkv|1073741824|22222222222222222222222222222222|/"

	// 1. Inline [电影] heading on first ED2K rejects BOTH line 1 and bare line 2 in TV search.
	inlineMovieED2K := Message{Text: "[电影] 某片名 " + ed2kA + "\n" + ed2kB + "\n"}
	if rows := Parse(inlineMovieED2K, resources.Query{MediaType: "tv", TMDBID: 108545}, true, true); len(rows) != 0 {
		t.Fatalf("inline [电影] ED2K leaked bare line 2 into TV search: %+v", rows)
	}

	// 2. Inline conflicting TMDB on first ED2K rejects BOTH line 1 and bare line 2.
	inlineConflictTMDB := Message{Text: "三体 TMDB:99999 " + ed2kA + "\n" + ed2kB + "\n"}
	if rows := Parse(inlineConflictTMDB, resources.Query{MediaType: "tv", TMDBID: 108545}, true, true); len(rows) != 0 {
		t.Fatalf("inline conflicting TMDB ED2K leaked bare line 2: %+v", rows)
	}

	// 3. Valid TV inline heading on first ED2K is inherited by bare line 2 (both merged AND when line 1 filtered out).
	inlineValidTV := Message{Text: "三体 S01 4K " + ed2kE1 + "\n" + ed2kE2 + "\n"}
	mergedRows := Parse(inlineValidTV, resources.Query{MediaType: "tv", TMDBID: 108545}, true, true)
	if len(mergedRows) != 1 || !strings.Contains(mergedRows[0].Title, "三体 S01 4K") || !strings.Contains(mergedRows[0].URL, "\n") {
		t.Fatalf("inline valid TV ED2K did not merge with block heading: %+v", mergedRows)
	}
	ep2Only := Parse(inlineValidTV, resources.Query{Title: "三体", MediaType: "tv", Season: 1, Episodes: []int{2}}, true, true)
	if len(ep2Only) != 1 || !strings.Contains(ep2Only[0].RawText, "三体 S01 4K") {
		t.Fatalf("bare ED2K line 2 did not inherit inline block heading when line 1 was filtered out: %+v", ep2Only)
	}

	// 4. Two hidden TextURL entities on the same line: "资源A 资源B 提取码：bb22" -> A has NO password, B gets "bb22".
	twoEntText := "三体 S01 资源A 三体 S02 资源B 提取码：bb22"
	entALabel := "三体 S01 资源A"
	entBLabel := "三体 S02 资源B"
	entBOff := strings.Index(twoEntText, entBLabel)
	twoEntMsg := Message{
		Text: twoEntText,
		Entities: []Entity{
			{Label: entALabel, URL: "https://115.com/s/entA", Offset: 0},
			{Label: entBLabel, URL: "https://115.com/s/entB", Offset: entBOff},
		},
	}
	entRows := Parse(twoEntMsg, resources.Query{MediaType: "tv", TMDBID: 108545}, true, true)
	if len(entRows) != 2 || entRows[0].Password != "" || entRows[1].Password != "bb22" {
		t.Fatalf("same-line hidden entities leaked passcode: %+v", entRows)
	}

	// 5. Heading line with passcode followed by 2 bare 115 links: link 2 MUST NOT inherit heading passcode.
	headingPassMsg := Message{
		Text: "三体 S02 4K 提取码：cc33\n" +
			"https://115.com/s/barefirst\n" +
			"https://115.com/s/baresecond\n",
	}
	hpRows := Parse(headingPassMsg, resources.Query{MediaType: "tv", TMDBID: 108545}, true, true)
	if len(hpRows) != 2 || hpRows[0].Title != "三体 S02 4K" || hpRows[1].Title != "三体 S02 4K" ||
		hpRows[0].Password != "cc33" || hpRows[1].Password != "" {
		t.Fatalf("second bare 115 link wrongly inherited heading passcode: %+v", hpRows)
	}
}

func TestParseED2KMergedHeadingAndMixedLineLinkSegmentation(t *testing.T) {
	const hexA = "0123456789abcdef0123456789abcdef"
	const hexB = "fedcba9876543210fedcba9876543210"
	const hexC = "11111111111111111111111111111111"

	// P1-① (1): Standalone heading "[电影] 某片 TMDB:99999" + inline prefix "4K ed2k://A" + bare "ed2k://B"
	// MUST merge standalone heading with inline prefix BEFORE filtering, rejecting BOTH A and B in TMDB 12345 full-TV search.
	conflictED2KMsg := Message{
		Text: "[电影] 某片 TMDB:99999\n" +
			"4K ed2k://|file|a.mkv|100|" + hexA + "|/\n" +
			"ed2k://|file|b.mkv|100|" + hexB + "|/",
	}
	if rows := Parse(conflictED2KMsg, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true); len(rows) != 0 {
		t.Fatalf("expected 0 rows for conflicting standalone heading + inline tag ED2K block, got %+v", rows)
	}
	// Also verify independent rejection when ONLY [电影] or ONLY conflicting TMDB is on the standalone heading.
	movieOnlyED2KMsg := Message{
		Text: "[电影] 某片\n" +
			"4K ed2k://|file|a.mkv|100|" + hexA + "|/\n" +
			"ed2k://|file|b.mkv|100|" + hexB + "|/",
	}
	if rows := Parse(movieOnlyED2KMsg, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true); len(rows) != 0 {
		t.Fatalf("expected 0 rows when standalone [电影] heading precedes inline-labeled ED2K, got %+v", rows)
	}
	tmdbOnlyED2KMsg := Message{
		Text: "某剧 TMDB:99999\n" +
			"4K ed2k://|file|Show.S01E01.mkv|100|" + hexA + "|/\n" +
			"ed2k://|file|Show.S01E02.mkv|100|" + hexB + "|/",
	}
	if rows := Parse(tmdbOnlyED2KMsg, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true); len(rows) != 0 {
		t.Fatalf("expected 0 rows when standalone conflicting TMDB precedes inline-labeled ED2K, got %+v", rows)
	}

	// P1-① (2): Valid TV standalone heading "[剧集] 某剧 TMDB:12345" + inline "4K ed2k://..." + bare "ed2k://..."
	// keeps BOTH links and inherits merged deduplicated heading + tag context across the whole block,
	// then resets cleanly on blank line / new standalone heading / non-ED2K block.
	validED2KMsg := Message{
		Text: "[剧集] 某剧 TMDB:12345\n" +
			"4K ed2k://|file|Show.S01E01.mkv|1073741824|" + hexA + "|/\n" +
			"ed2k://|file|Show.S01E02.mkv|1073741824|" + hexB + "|/\n" +
			"\n" +
			"[电影] 尾随电影\n" +
			"4K ed2k://|file|Movie.mkv|1073741824|" + hexC + "|/",
	}
	validBatch := Parse(validED2KMsg, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true)
	if len(validBatch) != 1 {
		t.Fatalf("expected 1 merged ED2K batch for valid TV block, got %d: %+v", len(validBatch), validBatch)
	}
	if validBatch[0].Title != "[剧集] 某剧 TMDB:12345 4K (2 个文件)" ||
		validBatch[0].Quality != "4K" ||
		!reflect.DeepEqual(validBatch[0].Episodes, []int{1, 2}) ||
		!strings.Contains(validBatch[0].URL, "\n") ||
		!strings.Contains(validBatch[0].RawText, "[剧集] 某剧 TMDB:12345 4K") {
		t.Fatalf("merged ED2K batch missing merged heading/tag context: %+v", validBatch[0])
	}
	// Single-episode query hitting ONLY the second bare ED2K line still inherits merged heading + 4K quality.
	ep2Rows := Parse(validED2KMsg, resources.Query{Title: "某剧", MediaType: "tv", TMDBID: 12345, Season: 1, Episodes: []int{2}}, false, true)
	if len(ep2Rows) != 1 || ep2Rows[0].Quality != "4K" || !strings.Contains(ep2Rows[0].RawText, "[剧集] 某剧 TMDB:12345 4K") {
		t.Fatalf("second bare ED2K line failed to inherit merged heading + 4K tag: %+v", ep2Rows)
	}
	// Token deduplication & passcode stripping when merging standalone heading + inline prefix.
	if got := mergeED2KBlockHeading("[剧集] 某剧 4K 提取码：ab12", "4K HDR 提取码：cd34"); got != "[剧集] 某剧 4K HDR" {
		t.Fatalf("mergeED2KBlockHeading unexpected: %q", got)
	}

	// P1-② (1): Mixed plainA + hiddenEntityB + "提取码：bb22" + plainC on the same line:
	// A gets "", B gets "bb22", C gets "" and C's title/rawText NEVER contains "bb22" or "提取码".
	mixedLine1 := "https://115cdn.com/s/swaaa111 资源B 提取码：bb22 https://115cdn.com/s/swccc333"
	offB := strings.Index(mixedLine1, "资源B")
	mixedMsg1 := Message{
		Text: mixedLine1,
		Entities: []Entity{
			{Label: "资源B", URL: "https://115cdn.com/s/swbbb222", Offset: offB},
		},
	}
	rows1 := Parse(mixedMsg1, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true)
	if len(rows1) != 3 {
		t.Fatalf("expected 3 rows on mixed line 1, got %d: %+v", len(rows1), rows1)
	}
	if rows1[0].URL != "https://115cdn.com/s/swaaa111" || rows1[0].Password != "" {
		t.Fatalf("row A unexpected: %+v", rows1[0])
	}
	if rows1[1].URL != "https://115cdn.com/s/swbbb222" || rows1[1].Password != "bb22" || rows1[1].Title != "资源B" {
		t.Fatalf("row B unexpected: %+v", rows1[1])
	}
	if rows1[2].URL != "https://115cdn.com/s/swccc333" || rows1[2].Password != "" ||
		strings.Contains(rows1[2].Title, "bb22") || strings.Contains(rows1[2].Title, "提取码") ||
		strings.Contains(rows1[2].RawText, "bb22") {
		t.Fatalf("row C leaked passcode bb22: %+v", rows1[2])
	}

	// P1-② (2): Reverse order (hiddenEntityA + "提取码：aa11" + plainB + hiddenEntityC + "提取码：cc33"):
	// A gets "aa11", B gets "", C gets "cc33".
	mixedLine2 := "资源A 提取码：aa11 https://115cdn.com/s/swbbb222 资源C 提取码：cc33"
	offA2 := strings.Index(mixedLine2, "资源A")
	offC2 := strings.Index(mixedLine2, "资源C")
	mixedMsg2 := Message{
		Text: mixedLine2,
		Entities: []Entity{
			{Label: "资源A", URL: "https://115cdn.com/s/swaaa111", Offset: offA2},
			{Label: "资源C", URL: "https://115cdn.com/s/swccc333", Offset: offC2},
		},
	}
	rows2 := Parse(mixedMsg2, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true)
	if len(rows2) != 3 {
		t.Fatalf("expected 3 rows on mixed line 2, got %d: %+v", len(rows2), rows2)
	}
	if rows2[0].URL != "https://115cdn.com/s/swaaa111" || rows2[0].Password != "aa11" || rows2[0].Title != "资源A" {
		t.Fatalf("reverse row A unexpected: %+v", rows2[0])
	}
	if rows2[1].URL != "https://115cdn.com/s/swbbb222" || rows2[1].Password != "" ||
		strings.Contains(rows2[1].Title, "aa11") || strings.Contains(rows2[1].Title, "cc33") {
		t.Fatalf("reverse row B leaked passcode: %+v", rows2[1])
	}
	if rows2[2].URL != "https://115cdn.com/s/swccc333" || rows2[2].Password != "cc33" || rows2[2].Title != "资源C" {
		t.Fatalf("reverse row C unexpected: %+v", rows2[2])
	}

	// P1-② (3): Overlapping TextURL entity whose visible label contains a plain URL text + non-leading gap passcode.
	overlapLabel := "点击 https://115cdn.com/s/shadow"
	overlapLine := overlapLabel + " 45.2GB 提取码：dd44 https://115cdn.com/s/plainnext"
	overlapMsg := Message{
		Text: overlapLine,
		Entities: []Entity{
			{Label: overlapLabel, URL: "https://115cdn.com/s/realent", Offset: 0},
			{Label: "https://115cdn.com/s/shadow", URL: "https://115cdn.com/s/dup", Offset: len("点击 ")},
		},
	}
	overlapRows := Parse(overlapMsg, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true)
	if len(overlapRows) != 2 || overlapRows[0].URL != "https://115cdn.com/s/realent" ||
		overlapRows[0].Password != "dd44" || overlapRows[0].Size != "45.2GB" ||
		overlapRows[1].URL != "https://115cdn.com/s/plainnext" || overlapRows[1].Password != "" {
		t.Fatalf("overlapping entity/plain deduplication or non-leading gap passcode failed: %+v", overlapRows)
	}
}

func TestParseConsecutiveED2KBlockSplitAndGapPrefixPasscodeOwnership(t *testing.T) {
	const hexA = "0123456789abcdef0123456789abcdef"
	const hexB = "fedcba9876543210fedcba9876543210"
	const hexC = "11111111111111111111111111111111"

	// P1-①: Consecutive 3-line ED2K where line 2 introduces a new inline heading "[电影] 乙 TMDB:99999":
	// Searching full-TV for "剧甲 TMDB:12345" MUST keep ONLY A, rejecting B AND bare C (never merging C into A).
	threeLineED2K := Message{
		Text: "剧甲 TMDB:12345 ed2k://|file|ShowA.S01E01.mkv|1073741824|" + hexA + "|/\n" +
			"[电影] 乙 TMDB:99999 ed2k://|file|MovieB.mkv|1073741824|" + hexB + "|/\n" +
			"ed2k://|file|MovieC.mkv|1073741824|" + hexC + "|/",
	}
	ed2kRows := Parse(threeLineED2K, resources.Query{Title: "剧甲", MediaType: "tv", TMDBID: 12345}, true, true)
	if len(ed2kRows) != 1 || strings.Contains(ed2kRows[0].URL, "\n") || !strings.Contains(ed2kRows[0].URL, "ShowA.S01E01.mkv") {
		t.Fatalf("expected only single ED2K A without B or C merged, got %+v", ed2kRows)
	}
	ed2kRowsNoTitle := Parse(threeLineED2K, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true)
	if len(ed2kRowsNoTitle) != 1 || strings.Contains(ed2kRowsNoTitle[0].URL, "\n") || !strings.Contains(ed2kRowsNoTitle[0].URL, "ShowA.S01E01.mkv") {
		t.Fatalf("expected only single ED2K A in TMDB-only full-TV search, got %+v", ed2kRowsNoTitle)
	}

	// Reverse consecutive ED2K blocks: rejected inline block followed without blank line by valid inline block + bare line.
	reverseThreeLineED2K := Message{
		Text: "[电影] 乙 TMDB:99999 ed2k://|file|MovieA.mkv|1073741824|" + hexA + "|/\n" +
			"剧甲 S01 TMDB:12345 ed2k://|file|ShowB.S01E01.mkv|1073741824|" + hexB + "|/\n" +
			"ed2k://|file|ShowB.S01E02.mkv|1073741824|" + hexC + "|/",
	}
	revRows := Parse(reverseThreeLineED2K, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true)
	if len(revRows) != 1 || !strings.Contains(revRows[0].URL, "\n") || !reflect.DeepEqual(revRows[0].Episodes, []int{1, 2}) {
		t.Fatalf("expected valid second inline ED2K block (B+C) to split cleanly from rejected A, got %+v", revRows)
	}

	// P1-② (1): "剧甲 提取码：aa11 明链A 剧乙 提取码：bb22 明链B" -> A keeps aa11, B gets bb22 and title "剧乙".
	case1 := Message{
		Text: "剧甲 提取码：aa11 https://115cdn.com/s/swaaa111 剧乙 提取码：bb22 https://115cdn.com/s/swbbb222",
	}
	r1 := Parse(case1, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true)
	if len(r1) != 2 || r1[0].Password != "aa11" || r1[0].Title != "剧甲" ||
		r1[1].Password != "bb22" || r1[1].Title != "剧乙" {
		t.Fatalf("case 1 prefix passcodes misassigned: %+v", r1)
	}

	// P1-② (2): "明链A 12.5GB 提取码：aa11 明链B" -> A gets aa11 (and 12.5GB), B has no password.
	case2 := Message{
		Text: "https://115cdn.com/s/swaaa111 12.5GB 提取码：aa11 https://115cdn.com/s/swbbb222",
	}
	r2 := Parse(case2, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true)
	if len(r2) != 2 || r2[0].Password != "aa11" || r2[0].Size != "12.5GB" || r2[1].Password != "" {
		t.Fatalf("case 2 size+passcode gap misassigned: %+v", r2)
	}
	// Bracketed quality/spec annotation "[4K] (500MB)" before passcode also belongs to left link A.
	case2Spec := Message{
		Text: "https://115cdn.com/s/swaaa111 [4K] (500MB) 提取码：aa11 https://115cdn.com/s/swbbb222",
	}
	r2Spec := Parse(case2Spec, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true)
	if len(r2Spec) != 2 || r2Spec[0].Password != "aa11" || r2Spec[0].Quality != "4K" || r2Spec[0].Size != "500MB" || r2Spec[1].Password != "" {
		t.Fatalf("case 2 bracketed spec+passcode gap misassigned: %+v", r2Spec)
	}

	// P1-② (3): "明链A 剧乙 提取码：bb22 明链B" -> A has NO password, B gets bb22 and title "剧乙".
	case3 := Message{
		Text: "https://115cdn.com/s/swaaa111 剧乙 提取码：bb22 https://115cdn.com/s/swbbb222",
	}
	r3 := Parse(case3, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true)
	if len(r3) != 2 || r3[0].Password != "" || r3[1].Password != "bb22" || r3[1].Title != "剧乙" {
		t.Fatalf("case 3 new title+passcode in gap wrongly given to left link: %+v", r3)
	}
}

func TestParseED2KSeasonEpisodeSubItemsAndDecoupledGapPasscode(t *testing.T) {
	const hexA = "0123456789abcdef0123456789abcdef"
	const hexB = "fedcba9876543210fedcba9876543210"
	const hexC = "11111111111111111111111111111111"
	const hexD = "22222222222222222222222222222222"

	// P1-① (1): Full season/episode sub-item labels ("S01E02", "1x03", "S01E01-E04", "S01E02v2",
	// "第1季第2集", "[01] 4K 12.5GB") MUST NOT split an active ED2K block or drop conflicting TMDB:99999.
	conflictSubItems := Message{
		Text: "剧乙 TMDB:99999 ed2k://|file|a.mkv|100|" + hexA + "|/\n" +
			"S01E02 ed2k://|file|b.mkv|100|" + hexB + "|/\n" +
			"1x03 ed2k://|file|c.mkv|100|" + hexC + "|/\n" +
			"S01E04-E05v2 4K 12.5GB ed2k://|file|d.mkv|100|" + hexD + "|/",
	}
	if rows := Parse(conflictSubItems, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true); len(rows) != 0 {
		t.Fatalf("expected 0 rows when sub-item ED2K lines follow conflicting TMDB:99999, got %+v", rows)
	}

	conflictCNSubItems := Message{
		Text: "[电影] 某片 ed2k://|file|a.mkv|100|" + hexA + "|/\n" +
			"第1季第2集 ed2k://|file|b.mkv|100|" + hexB + "|/\n" +
			"Season 1 EP03v2 ed2k://|file|c.mkv|100|" + hexC + "|/\n" +
			"[04] 1080P HDR ed2k://|file|d.mkv|100|" + hexD + "|/",
	}
	if rows := Parse(conflictCNSubItems, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true); len(rows) != 0 {
		t.Fatalf("expected 0 rows when CN/Season/index ED2K sub-items follow [电影] block, got %+v", rows)
	}

	// P1-① (2): Valid TV block "剧甲 TMDB:12345 ed2k://A\nS01E02 ed2k://B" merges A and B into one batch.
	validSubItems := Message{
		Text: "剧甲 TMDB:12345 ed2k://|file|a.mkv|1073741824|" + hexA + "|/\n" +
			"S01E02 ed2k://|file|b.mkv|1073741824|" + hexB + "|/",
	}
	validMerged := Parse(validSubItems, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true)
	if len(validMerged) != 1 || !strings.Contains(validMerged[0].URL, "\n") ||
		validMerged[0].Title != "剧甲 TMDB:12345 (2 个文件)" ||
		validMerged[0].Season != 1 || !reflect.DeepEqual(validMerged[0].Episodes, []int{2}) {
		t.Fatalf("expected A and B merged under 剧甲 TMDB:12345, got %+v", validMerged)
	}

	// P1-② (1): Left link has URL ?password=aa11 AND trailing "12.5GB 提取码：aa11" before "剧乙 提取码：bb22 明链B":
	// A keeps aa11 and absorbs 12.5GB; B gets bb22 and title "剧乙" (free of 12.5GB, aa11, bb22).
	urlPassAndGap := Message{
		Text: "剧甲 https://115cdn.com/s/swaaa111?password=aa11 12.5GB 提取码：aa11 剧乙 提取码：bb22 https://115cdn.com/s/swbbb222",
	}
	g1 := Parse(urlPassAndGap, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true)
	if len(g1) != 2 {
		t.Fatalf("expected 2 rows, got %d: %+v", len(g1), g1)
	}
	if g1[0].URL != "https://115cdn.com/s/swaaa111" || g1[0].Password != "aa11" || g1[0].Title != "剧甲" || g1[0].Size != "12.5GB" {
		t.Fatalf("row A unexpected: %+v", g1[0])
	}
	if g1[1].URL != "https://115cdn.com/s/swbbb222" || g1[1].Password != "bb22" || g1[1].Title != "剧乙" ||
		g1[1].Size != "" || strings.Contains(g1[1].RawText, "12.5GB") ||
		strings.Contains(g1[1].RawText, "aa11") || strings.Contains(g1[1].RawText, "bb22") {
		t.Fatalf("row B polluted by left link gap metadata/passcode: %+v", g1[1])
	}

	// P1-② (2): Left link has prefix "提取码：aa11" AND trailing "12.5GB 提取码：xx99" before "剧乙 提取码：bb22 明链B":
	// A preserves original prefix passcode aa11 (NOT overwritten by xx99) and absorbs 12.5GB; B gets bb22 and title "剧乙".
	prefixPassAndConflictGap := Message{
		Text: "剧甲 提取码：aa11 https://115cdn.com/s/swaaa111 12.5GB 提取码：xx99 剧乙 提取码：bb22 https://115cdn.com/s/swbbb222",
	}
	g2 := Parse(prefixPassAndConflictGap, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true)
	if len(g2) != 2 {
		t.Fatalf("expected 2 rows, got %d: %+v", len(g2), g2)
	}
	if g2[0].Password != "aa11" || g2[0].Title != "剧甲" || g2[0].Size != "12.5GB" {
		t.Fatalf("row A failed to preserve prefix passcode aa11 or absorb size: %+v", g2[0])
	}
	if g2[1].Password != "bb22" || g2[1].Title != "剧乙" || g2[1].Size != "" ||
		strings.Contains(g2[1].RawText, "xx99") || strings.Contains(g2[1].RawText, "12.5GB") {
		t.Fatalf("row B unexpected: %+v", g2[1])
	}
}

func TestParseLongestPrefixMetadataTokensInED2KAndSameLineGap(t *testing.T) {
	const hexA = "0123456789abcdef0123456789abcdef"
	const hexB = "fedcba9876543210fedcba9876543210"
	const hexC = "11111111111111111111111111111111"
	const hexD = "22222222222222222222222222222222"

	// 1. Conflicting TMDB ED2K block followed by DV, DVD, DVDRip (and other shared-prefix specs)
	// MUST NOT treat DVD / DVDRip as new block titles when searching another TMDB full-TV.
	ed2kDVDBlock := Message{
		Text: "剧乙 TMDB:99999 ed2k://|file|a.mkv|100|" + hexA + "|/\n" +
			"DV ed2k://|file|b.mkv|100|" + hexB + "|/\n" +
			"DVD ed2k://|file|c.mkv|100|" + hexC + "|/\n" +
			"DVDRip ed2k://|file|d.mkv|100|" + hexD + "|/",
	}
	if rows := Parse(ed2kDVDBlock, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true); len(rows) != 0 {
		t.Fatalf("expected DV / DVD / DVDRip ED2K lines to inherit conflicting TMDB block and be rejected, got %+v", rows)
	}

	sharedPrefixSpecs := []string{
		"DV", "DVD", "DVDRip",
		"HDR", "HDR10", "HDR10+",
		"WEB", "WEBRip", "WEB-DL",
		"BD", "BDMV", "BDRip", "BluRay",
		"DTS", "DTS:X", "DTS-HD", "DTS-HD MA",
		"DD", "DDP", "DD+",
		"1080I", "1080P",
	}
	for _, spec := range sharedPrefixSpecs {
		singleSpecED2K := Message{
			Text: "剧乙 TMDB:99999 ed2k://|file|a.mkv|100|" + hexA + "|/\n" +
				spec + " ed2k://|file|b.mkv|100|" + hexB + "|/",
		}
		if rows := Parse(singleSpecED2K, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true); len(rows) != 0 {
			t.Fatalf("spec %q split conflicting TMDB ED2K block: %+v", spec, rows)
		}

		// 2. Same-line multi-link: "明链A <spec> 提取码：aa11 剧乙 提取码：bb22 明链B"
		// consumes "<spec> + aa11" on left link A and assigns bb22 + pure title "剧乙" to right link B.
		sameLine := Message{
			Text: "https://115cdn.com/s/swaaa111 " + spec + " 提取码：aa11 剧乙 提取码：bb22 https://115cdn.com/s/swbbb222",
		}
		rows := Parse(sameLine, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true)
		if len(rows) != 2 {
			t.Fatalf("spec %q expected 2 rows, got %d: %+v", spec, len(rows), rows)
		}
		if rows[0].URL != "https://115cdn.com/s/swaaa111" || rows[0].Password != "aa11" {
			t.Fatalf("spec %q left link A did not get aa11: %+v", spec, rows[0])
		}
		if rows[1].URL != "https://115cdn.com/s/swbbb222" || rows[1].Password != "bb22" || rows[1].Title != "剧乙" ||
			strings.Contains(rows[1].RawText, "aa11") || strings.Contains(rows[1].RawText, "bb22") ||
			strings.Contains(strings.ToUpper(rows[1].RawText), strings.ToUpper(spec)) {
			t.Fatalf("spec %q right link B polluted: %+v", spec, rows[1])
		}
	}
}

func TestParseInlineURLButtonsAndGenericAnchorCardContext(t *testing.T) {
	// 1. Telegram inline KeyboardButtonURL ("🔗 网盘链接") with multi-line movie card + passcode + non-resource button.
	movieCard := Message{
		Text: "第 1 页\n" +
			"🎬 盗梦空间 (2010)\n" +
			"⭐️ 评分：8.4 | TMDB: 27205\n" +
			"📦 大小：18.5GB\n" +
			"🏷 标签：4K HDR 杜比视界 中英字幕\n" +
			"🔗 来源：https://example.test/post/123\n" +
			"🔑 提取码：ab12\n",
		Buttons: []Button{
			{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/inception115"},
			{Text: "加入频道", URL: "https://t.me/ayclub"},
		},
	}
	rows := Parse(movieCard, resources.Query{Title: "盗梦空间", MediaType: "movie", TMDBID: 27205}, true, true)
	if len(rows) != 1 {
		t.Fatalf("expected 1 inline button candidate, got %d: %+v", len(rows), rows)
	}
	got := rows[0]
	if got.Kind != "115" || got.URL != "https://115cdn.com/s/inception115" || got.Password != "ab12" {
		t.Fatalf("unexpected url/pass: %+v", got)
	}
	if got.Title == "网盘链接" || got.Title == "🔗 网盘链接" || !strings.Contains(got.Title, "盗梦空间") || !strings.Contains(got.Title, "4K") {
		t.Fatalf("generic button label replaced movie title: %+v", got)
	}
	if got.Size != "18.5GB" || !strings.EqualFold(got.Quality, "4K") {
		t.Fatalf("missing size/quality metadata: %+v", got)
	}
	for _, forbidden := range []string{"http://", "https://", "115cdn.com", "example.test", "提取码", "ab12", "网盘链接", "第 1 页"} {
		if strings.Contains(got.Title, forbidden) || strings.Contains(got.RawText, forbidden) {
			t.Fatalf("forbidden token %q leaked into Title=%q RawText=%q", forbidden, got.Title, got.RawText)
		}
	}

	// 2. Inline URL button on a TV ongoing card ("S01 更至14集 4K HDR 18.5GB").
	tvCard := Message{
		Text: "📺 三体 (2023)\n" +
			"📌 状态：S01 更至14集\n" +
			"📦 大小：18.5GB\n" +
			"🏷 规格：4K HDR 简繁中字\n",
		Buttons: []Button{
			{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/santi14?password=xy99"},
		},
	}
	tvRows := Parse(tvCard, resources.Query{MediaType: "tv", TMDBID: 108545}, true, true)
	if len(tvRows) != 1 || tvRows[0].Season != 1 || tvRows[0].Through != 14 || tvRows[0].Size != "18.5GB" ||
		tvRows[0].Password != "xy99" || !strings.Contains(tvRows[0].Title, "三体") || strings.Contains(tvRows[0].Title, "网盘链接") {
		t.Fatalf("TV inline button card failed: %+v", tvRows)
	}
	// Same TV card MUST be rejected in movie search!
	if leaked := Parse(tvCard, resources.Query{MediaType: "movie", TMDBID: 108545}, true, true); len(leaked) != 0 {
		t.Fatalf("TV inline button card leaked into movie search: %+v", leaked)
	}

	// 3. Inline URL button with conflicting TMDB ID (plain TMDB:99999 AND themoviedb.org URL) MUST be rejected.
	for _, conflictBody := range []string{
		"🎬 盗梦空间 (2010)\nTMDB: 99999\n📦 大小：18.5GB\n",
		"🎬 盗梦空间 (2010)\n🔗 https://www.themoviedb.org/movie/99999\n📦 大小：18.5GB\n",
	} {
		conflictMsg := Message{
			Text:    conflictBody,
			Buttons: []Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/conflictbtn"}},
		}
		if gotConflict := Parse(conflictMsg, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true); len(gotConflict) != 0 {
			t.Fatalf("conflicting TMDB inline button was not rejected: %+v", gotConflict)
		}
	}

	// 4. Blank-line separated single-resource card + generic TextURL entities ("🔗 网盘链接", "网盘地址", "点击获取", "立即查看", "115网盘", "点此打开", "资源链接").
	for _, anchor := range []string{"网盘链接", "🔗 网盘链接", "网盘地址", "点击获取", "立即查看", "115网盘", "点此打开", "资源链接"} {
		t.Run("generic_texturl_"+anchor, func(t *testing.T) {
			prefix := "🎬 盗梦空间 (2010)\n\n📦 大小：18.5GB\n🏷 标签：4K HDR 中字\n🔑 提取码：cd34\n\n🔗 "
			if strings.HasPrefix(anchor, "🔗") {
				prefix = "🎬 盗梦空间 (2010)\n\n📦 大小：18.5GB\n🏷 标签：4K HDR 中字\n🔑 提取码：cd34\n\n"
			}
			fullText := prefix + anchor
			msg := Message{
				Text: fullText,
				Entities: []Entity{
					{Label: anchor, URL: "https://115cdn.com/s/cardent", Offset: len(prefix)},
				},
			}
			entRows := Parse(msg, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
			if len(entRows) != 1 {
				t.Fatalf("anchor %q expected 1 row, got %+v", anchor, entRows)
			}
			r := entRows[0]
			if !strings.Contains(r.Title, "盗梦空间") || !strings.Contains(r.Title, "4K") ||
				r.Size != "18.5GB" || r.Password != "cd34" {
				t.Fatalf("anchor %q lost card metadata: %+v", anchor, r)
			}
			if strings.Contains(r.Title, "网盘") || strings.Contains(r.Title, "点击") || strings.Contains(r.Title, "cd34") ||
				strings.Contains(r.RawText, "cd34") || strings.Contains(r.RawText, "https://") {
				t.Fatalf("anchor %q leaked placeholder/passcode/URL: Title=%q RawText=%q", anchor, r.Title, r.RawText)
			}
		})
	}

	// 5. Multi-block list with two different works both using generic "🔗 网盘链接":
	//    strictly isolated per block, NEVER mixes titles across blocks, and still rejects conflicting TMDB.
	block1Head := "🎬 盗梦空间 (2010) TMDB:27205\n📦 大小：18.5GB\n🏷 标签：4K HDR 中字\n🔗 "
	block1Anchor := "网盘链接"
	block2Sep := "\n\n🎬 星际穿越 (2014) TMDB:157336\n📦 大小：25.0GB\n🏷 标签：1080P 中字\n🔗 "
	block2Anchor := "网盘链接"
	multiText := block1Head + block1Anchor + block2Sep + block2Anchor
	off1 := len(block1Head)
	off2 := len(block1Head) + len(block1Anchor) + len(block2Sep)
	multiCardMsg := Message{
		Text: multiText,
		Entities: []Entity{
			{Label: block1Anchor, URL: "https://115cdn.com/s/inception1", Offset: off1},
			{Label: block2Anchor, URL: "https://115cdn.com/s/interstellar2", Offset: off2},
		},
	}
	// Searching TMDB 27205 keeps ONLY Inception and rejects Interstellar.
	onlyInception := Parse(multiCardMsg, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
	if len(onlyInception) != 1 || onlyInception[0].URL != "https://115cdn.com/s/inception1" ||
		!strings.Contains(onlyInception[0].Title, "盗梦空间") || strings.Contains(onlyInception[0].Title, "星际穿越") ||
		onlyInception[0].Size != "18.5GB" {
		t.Fatalf("multi-block TMDB 27205 filter/isolation failed: %+v", onlyInception)
	}
	// Searching without TMDB filter returns BOTH blocks with completely isolated titles and sizes.
	bothBlocks := Parse(multiCardMsg, resources.Query{MediaType: "movie"}, true, true)
	if len(bothBlocks) != 2 {
		t.Fatalf("expected 2 isolated movie blocks, got %+v", bothBlocks)
	}
	if !strings.Contains(bothBlocks[0].Title, "盗梦空间") || strings.Contains(bothBlocks[0].Title, "星际穿越") || bothBlocks[0].Size != "18.5GB" {
		t.Fatalf("block 1 contaminated: %+v", bothBlocks[0])
	}
	if !strings.Contains(bothBlocks[1].Title, "星际穿越") || strings.Contains(bothBlocks[1].Title, "盗梦空间") || bothBlocks[1].Size != "25.0GB" {
		t.Fatalf("block 2 contaminated: %+v", bothBlocks[1])
	}
}

func TestSanitizeDisplayTextAndZeroLeakInCandidates(t *testing.T) {
	raw := "🎬 盗梦空间 4K (pwd=sec_pwd1) [receive_code: rc_code2] password=\"pw_3\" 提取码：【tq_4】 访问码: fw_5 密码=mm_6 " +
		"tg://resolve?domain=ayclub&start=tg_sec7 https://example.test/p(1)?pwd=u8 ed2k://|server|1.2.3.4|4661|/ magnet:?xt=urn:btih:abc"
	got := SanitizeDisplayText(raw)
	if got != "🎬 盗梦空间 4K" {
		t.Fatalf("SanitizeDisplayText(%q) = %q, want %q", raw, got, "🎬 盗梦空间 4K")
	}

	msg := Message{
		Text: "🎬 盗梦空间 (2010) 4K tg://join?invite=secret_inv\n" +
			"receive_code=rc9988\n",
		Buttons: []Button{
			{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/inc_rc"},
		},
	}
	rows := Parse(msg, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
	if len(rows) != 1 || rows[0].Password != "rc9988" {
		t.Fatalf("expected receive_code extracted for single-card 115 button, got %+v", rows)
	}
	for _, secret := range []string{"tg://", "secret_inv", "receive_code", "rc9988", "115cdn.com", "https://"} {
		if strings.Contains(rows[0].Title, secret) || strings.Contains(rows[0].RawText, secret) {
			t.Fatalf("secret %q leaked into Title=%q RawText=%q", secret, rows[0].Title, rows[0].RawText)
		}
	}

	msgPwd := Message{
		Text: "🎬 盗梦空间 2160P pwd: pw7766 https://115cdn.com/s/inc_pwd ?receive_code=leak99 tg://resolve?domain=x",
	}
	rowsPwd := Parse(msgPwd, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
	if len(rowsPwd) != 1 || rowsPwd[0].Password != "pw7766" {
		t.Fatalf("expected pwd extracted for inline 115 link, got %+v", rowsPwd)
	}
	for _, secret := range []string{"pwd", "pw7766", "receive_code", "leak99", "tg://", "resolve"} {
		if strings.Contains(rowsPwd[0].Title, secret) || strings.Contains(rowsPwd[0].RawText, secret) {
			t.Fatalf("secret %q leaked into Title=%q RawText=%q", secret, rowsPwd[0].Title, rowsPwd[0].RawText)
		}
	}
}

func TestMultiWorkButtonsIsolationNoSharedFirstPasscodeAndDropAmbiguousGenericButton(t *testing.T) {
	// 1. Pure-button multi-work message: NEVER merges works and NEVER applies first passcode to all buttons.
	pureButtonMulti := Message{
		Text: "1. 🎬 盗梦空间 (2010) 4K 提取码：aa11\n" +
			"2. 🎬 星际穿越 (2014) 1080P 提取码：bb22\n",
		Buttons: []Button{
			{Text: "🎬 盗梦空间 4K", URL: "https://115cdn.com/s/inc_btn"},
			{Text: "🎬 星际穿越 1080P 提取码:cc33", URL: "https://115cdn.com/s/int_btn"},
		},
	}
	multiRows := Parse(pureButtonMulti, resources.Query{MediaType: "movie"}, true, true)
	if len(multiRows) != 2 {
		t.Fatalf("expected 2 isolated button works, got %d: %+v", len(multiRows), multiRows)
	}
	if multiRows[0].Title != "盗梦空间 4K" || strings.Contains(multiRows[0].Title, "星际穿越") || multiRows[0].Password != "" {
		t.Fatalf("button 0 wrongly inherited multi-work body or first passcode aa11: %+v", multiRows[0])
	}
	if multiRows[1].Title != "星际穿越 1080P" || strings.Contains(multiRows[1].Title, "盗梦空间") || multiRows[1].Password != "cc33" {
		t.Fatalf("button 1 unexpected: %+v", multiRows[1])
	}

	// 2. Single-card message with MULTIPLE 115 buttons + single body passcode:
	//    both inherit single-card heading, NEITHER blindly gets body passcode unless button carries its own.
	singleCardTwo115Btns := Message{
		Text: "🎬 盗梦空间 (2010) TMDB:27205\n" +
			"📦 大小：18.5GB\n" +
			"🔑 提取码：aa11\n",
		Buttons: []Button{
			{Text: "4K REMUX", URL: "https://115cdn.com/s/inc_4k"},
			{Text: "1080P 中字 pwd=bb22", URL: "https://115cdn.com/s/inc_1080"},
		},
	}
	twoBtns := Parse(singleCardTwo115Btns, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
	if len(twoBtns) != 2 {
		t.Fatalf("expected 2 single-card buttons, got %+v", twoBtns)
	}
	if !strings.Contains(twoBtns[0].Title, "盗梦空间") || !strings.Contains(twoBtns[0].Title, "4K") || twoBtns[0].Password != "" {
		t.Fatalf("button 0 must keep card heading and NOT blindly inherit shared body passcode: %+v", twoBtns[0])
	}
	if !strings.Contains(twoBtns[1].Title, "盗梦空间") || !strings.Contains(twoBtns[1].Title, "1080P") || twoBtns[1].Password != "bb22" ||
		strings.Contains(twoBtns[1].Title, "bb22") {
		t.Fatalf("button 1 must keep card heading and use only its dedicated passcode bb22: %+v", twoBtns[1])
	}

	// 3. Multi-block body messages (linked+linked, linked+unlinked, blank-line unlinked+unlinked, conflicting TMDBs)
	//    with generic placeholder button ("🔗 网盘链接") MUST directly discard the ambiguous generic button!
	ambiguousCases := []struct {
		name     string
		msg      Message
		wantURLs []string
	}{
		{
			name: "two_linked_blocks_plus_generic_button",
			msg: Message{
				Text: "🎬 盗梦空间 (2010) 4K https://115cdn.com/s/body1\n\n" +
					"🎬 星际穿越 (2014) 1080P https://115cdn.com/s/body2\n",
				Buttons: []Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/ambig_btn"}},
			},
			wantURLs: []string{"https://115cdn.com/s/body1", "https://115cdn.com/s/body2"},
		},
		{
			name: "linked_block_plus_trailing_unlinked_block_with_generic_button",
			msg: Message{
				Text: "🎬 盗梦空间 (2010) 4K https://115cdn.com/s/body1\n\n" +
					"🎬 星际穿越 (2014) 1080P\n📦 大小：20GB\n",
				Buttons: []Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/ambig_btn2"}},
			},
			wantURLs: []string{"https://115cdn.com/s/body1"},
		},
		{
			name: "pure_button_two_unlinked_blocks_with_generic_buttons",
			msg: Message{
				Text: "🎬 盗梦空间 (2010) TMDB:27205\n\n🎬 星际穿越 (2014) TMDB:157336\n",
				Buttons: []Button{
					{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/ambig_a"},
					{Text: "点击获取", URL: "https://115cdn.com/s/ambig_b"},
				},
			},
			wantURLs: []string{},
		},
		{
			name: "single_block_conflicting_two_tmdb_ids_with_generic_button",
			msg: Message{
				Text:    "🎬 合集 TMDB:27205 / TMDB:157336\n",
				Buttons: []Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/ambig_tmdb"}},
			},
			wantURLs: []string{},
		},
	}
	for _, tc := range ambiguousCases {
		t.Run(tc.name, func(t *testing.T) {
			// Even on a TMDB-only query (Title == ""), ambiguous generic buttons MUST be dropped!
			got := Parse(tc.msg, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
			gotURLs := make([]string, 0, len(got))
			for _, r := range got {
				gotURLs = append(gotURLs, r.URL)
			}
			if !reflect.DeepEqual(gotURLs, tc.wantURLs) {
				t.Fatalf("got URLs %v, want %v (full=%+v)", gotURLs, tc.wantURLs, got)
			}
		})
	}
}

func TestRawTMDBURLMediaTypeFieldsAndSpecPrefixRetainsCardHeading(t *testing.T) {
	// 1. Same-line themoviedb.org URLs (before or after link) extracted BEFORE URL sanitization.
	sameLineTMDBMsg := Message{
		Text: "盗梦空间 4K https://www.themoviedb.org/movie/99999 https://115cdn.com/s/wrong_inline_before\n" +
			"盗梦空间 4K https://115cdn.com/s/wrong_inline_after https://www.themoviedb.org/movie/99999\n" +
			"盗梦空间 4K https://www.themoviedb.org/tv/27205 https://115cdn.com/s/wrong_tv_ns\n" +
			"盗梦空间 4K https://www.themoviedb.org/movie/27205 https://115cdn.com/s/right_inline\n",
	}
	tmdbRows := Parse(sameLineTMDBMsg, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
	if len(tmdbRows) != 1 || tmdbRows[0].URL != "https://115cdn.com/s/right_inline" {
		t.Fatalf("expected only right_inline after raw themoviedb.org validation, got %+v", tmdbRows)
	}
	if strings.Contains(tmdbRows[0].Title, "themoviedb") || strings.Contains(tmdbRows[0].RawText, "https://") {
		t.Fatalf("themoviedb URL leaked into Title/RawText: %+v", tmdbRows[0])
	}

	// 2. Full-width colon TMDB：ID and explicit media-type fields (类型：电影, 类型:电影, 类型：剧集, 分类：电影, 分类：剧集).
	mediaFieldsMsg := Message{
		Text: "🎬 盗梦空间\n类型：电影 | TMDB：27205\nhttps://115cdn.com/s/m_ok1\n\n" +
			"🎬 盗梦空间2\n分类:电影 | TMDB：99999\nhttps://115cdn.com/s/m_bad_tmdb\n\n" +
			"📺 某剧\n类型：剧集 | TMDB：27205\nhttps://115cdn.com/s/tv_skip_in_movie\n\n" +
			"📺 某剧2\n分类：剧集\nhttps://115cdn.com/s/tv_skip2\n",
	}
	mRows := Parse(mediaFieldsMsg, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
	if len(mRows) != 1 || mRows[0].URL != "https://115cdn.com/s/m_ok1" || mRows[0].Title != "盗梦空间" {
		t.Fatalf("movie query failed on explicit 类型/分类/TMDB： fields: %+v", mRows)
	}

	tvFieldsMsg := Message{
		Text: "🎬 某片\n类型:电影\nhttps://115cdn.com/s/m_skip1\n\n" +
			"🎬 某片2\n分类：电影\nhttps://115cdn.com/s/m_skip2\n\n" +
			"📺 三体 S01 全集\n类型：剧集 | TMDB：108545\nhttps://115cdn.com/s/tv_ok1\n",
	}
	tRows := Parse(tvFieldsMsg, resources.Query{MediaType: "tv", TMDBID: 108545}, true, true)
	if len(tRows) != 1 || tRows[0].URL != "https://115cdn.com/s/tv_ok1" {
		t.Fatalf("tv query failed on explicit 类型:电影 / 分类：电影 / 类型：剧集 fields: %+v", tRows)
	}

	// 3. Spec-prefixed lines (4K / 2160P / 1080P / TextURL spec) merge with card heading without losing card main title!
	specCardHead := "🎬 盗梦空间 (2010)\n类型：电影 | TMDB：27205\n📦 大小：18.5GB\n"
	specLine1 := "4K HDR：https://115cdn.com/s/spec_plain4k\n"
	specLine2Prefix := "2160P REMUX："
	specLine2Anchor := "网盘链接"
	specLine3Sep := "\n"
	specLine3Anchor := "1080P 中英字幕"
	fullSpecText := specCardHead + specLine1 + specLine2Prefix + specLine2Anchor + specLine3Sep + specLine3Anchor
	off2 := len(specCardHead) + len(specLine1) + len(specLine2Prefix)
	off3 := off2 + len(specLine2Anchor) + len(specLine3Sep)
	specCardMsg := Message{
		Text: fullSpecText,
		Entities: []Entity{
			{Label: specLine2Anchor, URL: "https://115cdn.com/s/spec_ent2160", Offset: off2},
			{Label: specLine3Anchor, URL: "https://115cdn.com/s/spec_ent1080", Offset: off3},
		},
	}
	specRows := Parse(specCardMsg, resources.Query{Title: "盗梦空间", MediaType: "movie", TMDBID: 27205}, true, true)
	if len(specRows) != 3 {
		t.Fatalf("expected all 3 spec-prefixed card links to retain card heading and match title, got %+v", specRows)
	}
	wantTitles := []string{
		"盗梦空间 (2010) 4K HDR",
		"盗梦空间 (2010) 2160P REMUX",
		"盗梦空间 (2010) 1080P 中英字幕",
	}
	for i, want := range wantTitles {
		if specRows[i].Title != want {
			t.Fatalf("specRows[%d].Title = %q, want %q (full=%+v)", i, specRows[i].Title, want, specRows[i])
		}
	}
}

func TestGenericED2KButtonWithCardBodyAlwaysValidatesRealFilename(t *testing.T) {
	const hex1 = "0123456789abcdef0123456789abcdef"
	const hex2 = "fedcba9876543210fedcba9876543210"

	// 1. Card body has NO TV markers, but ED2K filename has S01E02:
	//    MUST be rejected in movie search, and MUST extract Season=1, Episodes=[2] in TV search!
	ed2kEpURL := "ed2k://|file|Inception.S01E02.2160p.mkv|2147483648|" + hex1 + "|/"
	msgEp := Message{
		Text: "🎬 盗梦空间\n📦 大小：2.0GB\n🏷 标签：4K HDR\n",
		Buttons: []Button{
			{Text: "🔗 下载链接", URL: ed2kEpURL},
		},
	}
	if movieLeak := Parse(msgEp, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true); len(movieLeak) != 0 {
		t.Fatalf("generic ED2K button with S01E02 filename leaked into movie search: %+v", movieLeak)
	}
	tvHit := Parse(msgEp, resources.Query{MediaType: "tv", TMDBID: 27205, Season: 1, Episodes: []int{2}}, false, true)
	if len(tvHit) != 1 || tvHit[0].Season != 1 || !reflect.DeepEqual(tvHit[0].Episodes, []int{2}) {
		t.Fatalf("generic ED2K button with card body failed to recognize S01E02 from filename: %+v", tvHit)
	}

	// 2. Card body has NO TMDB ID, but ED2K filename carries conflicting TMDB_99999:
	//    MUST be rejected when searching TMDB 27205 (both inline button and generic TextURL entity)!
	ed2kConflictURL := "ed2k://|file|Inception.2010.TMDB_99999.2160p.mkv|2147483648|" + hex2 + "|/"
	msgConflictBtn := Message{
		Text: "🎬 盗梦空间 (2010)\n📦 大小：2.0GB\n",
		Buttons: []Button{
			{Text: "电驴下载", URL: ed2kConflictURL},
		},
	}
	if got := Parse(msgConflictBtn, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true); len(got) != 0 {
		t.Fatalf("generic ED2K button with conflicting TMDB in filename was not filtered: %+v", got)
	}

	entPrefix := "🎬 盗梦空间 (2010)\n📦 大小：2.0GB\n🔗 "
	entAnchor := "下载链接"
	msgConflictEnt := Message{
		Text: entPrefix + entAnchor,
		Entities: []Entity{
			{Label: entAnchor, URL: ed2kConflictURL, Offset: len(entPrefix)},
		},
	}
	if got := Parse(msgConflictEnt, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true); len(got) != 0 {
		t.Fatalf("generic ED2K TextURL entity with conflicting TMDB in filename was not filtered: %+v", got)
	}
}

func TestSameLineGapPrefixedSizeBelongsToLeftLink(t *testing.T) {
	prefixedSizes := []struct {
		field    string
		wantSize string
	}{
		{"大小：12GB", "12GB"},
		{"大小: 12.5GB", "12.5GB"},
		{"体积：12GB", "12GB"},
		{"体积: 12.5GB", "12.5GB"},
		{"容量：45.2GiB", "45.2GiB"},
		{"尺寸：800MB", "800MB"},
		{"尺寸: 800M", "800M"},
		{"Size: 18.4GB", "18.4GB"},
		{"Size：18.4GB", "18.4GB"},
	}
	for _, tc := range prefixedSizes {
		t.Run(tc.field, func(t *testing.T) {
			msg := Message{
				Text: "https://115cdn.com/s/swaaa111 " + tc.field + " 提取码：aa11 剧乙 提取码：bb22 https://115cdn.com/s/swbbb222",
			}
			rows := Parse(msg, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true)
			if len(rows) != 2 {
				t.Fatalf("expected 2 rows for %q, got %+v", tc.field, rows)
			}
			if rows[0].URL != "https://115cdn.com/s/swaaa111" || rows[0].Password != "aa11" || rows[0].Size != tc.wantSize {
				t.Fatalf("left link A misparsed for %q: %+v", tc.field, rows[0])
			}
			if rows[1].URL != "https://115cdn.com/s/swbbb222" || rows[1].Password != "bb22" || rows[1].Title != "剧乙" ||
				rows[1].Size != "" || strings.Contains(rows[1].RawText, "aa11") || strings.Contains(rows[1].RawText, "12") {
				t.Fatalf("right link B polluted for %q: %+v", tc.field, rows[1])
			}
		})
	}

	// Counter-example: "大小姐" is a real title (not size prefix + value) and must stay with right link B.
	counterMsg := Message{
		Text: "https://115cdn.com/s/swaaa111 大小姐 提取码：bb22 https://115cdn.com/s/swbbb222",
	}
	cRows := Parse(counterMsg, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true)
	if len(cRows) != 2 || cRows[0].Password != "" || cRows[1].Password != "bb22" || cRows[1].Title != "大小姐" {
		t.Fatalf("title starting with 大小 without size value wrongly assigned to left link: %+v", cRows)
	}
}

func TestParserExcludesSynopsisAndNegatedRemarkFromQualityAndRawText(t *testing.T) {
	negCard := Message{
		Text: "🎬 盗梦空间 (2010)\n" +
			"📦 大小：8.5GB\n" +
			"📝 简介：不含4K / 非HDR / 无杜比视界，主角用4K设备拍摄REMUX画面\n" +
			"📖 剧情：2160P梦境特效故事\n" +
			"💡 备注：不含4K / 非HDR / 无杜比视界 / non-REMUX / no 2160p\n",
		Buttons: []Button{
			{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/neg_card"},
		},
	}
	rows := Parse(negCard, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %+v", rows)
	}
	if rows[0].Quality != "" {
		t.Fatalf("expected empty Quality for synopsis/negated remark card, got %q (RawText=%q)", rows[0].Quality, rows[0].RawText)
	}
	for _, bad := range []string{"4K", "HDR", "杜比视界", "REMUX", "2160P", "2160p"} {
		if strings.Contains(rows[0].RawText, bad) {
			t.Fatalf("negated/synopsis token %q leaked into RawText=%q", bad, rows[0].RawText)
		}
	}
}

func TestWrappedPasscodesWithInnerSpacesAndNon115URLPasscodeIsolation(t *testing.T) {
	// P1-①: Bracket/quote-wrapped passcodes with inner spaces must be stripped in full without leaving code tokens.
	cases := []struct {
		input string
		want  string
		code  string
	}{
		{"盗梦空间 pwd=[ ab12 ] 4K", "盗梦空间 4K", "ab12"},
		{"盗梦空间 pwd=( cd34 ) 4K", "盗梦空间 4K", "cd34"},
		{"盗梦空间 提取码：【 ef56 】 4K", "盗梦空间 4K", "ef56"},
		{"盗梦空间 receive_code: [gh78] 4K", "盗梦空间 4K", "gh78"},
		{"盗梦空间 password={ ij_90 } 4K", "盗梦空间 4K", "ij_90"},
		{"盗梦空间 访问码：` kl-12 ` 4K", "盗梦空间 4K", "kl-12"},
		{"盗梦空间 (pwd=[ mn34 ]) 4K", "盗梦空间 4K", "mn34"},
		{"盗梦空间 (4K, pwd=[ op56 ])", "盗梦空间 (4K)", "op56"},
	}
	for _, tc := range cases {
		if gotCode := extractPasscode(tc.input); gotCode != tc.code {
			t.Fatalf("extractPasscode(%q) = %q, want %q", tc.input, gotCode, tc.code)
		}
		if gotClean := SanitizeDisplayText(tc.input); gotClean != tc.want {
			t.Fatalf("SanitizeDisplayText(%q) = %q, want %q", tc.input, gotClean, tc.want)
		}
	}
	if !isPasscodeOnlyLine("提取码：【 ab12 】") || !isPasscodeOnlyLine("pwd=[ ab12 ]") {
		t.Fatal("expected wrapped passcode lines with inner spaces to be recognized as passcode-only lines")
	}

	// P1-②: Non-115 source URLs carrying ?pwd=ab12 / ?receive_code=cd34 MUST NEVER bind to 115 buttons or 115 links!
	non115URLWithBtn := Message{
		Text: "🎬 盗梦空间 (2010) TMDB:27205\n" +
			"📦 大小：18.5GB\n" +
			"🔗 来源：https://example.com/item?pwd=ab12&receive_code=cd34\n" +
			"🔗 频道：tg://resolve?domain=ayclub&pwd=ef56\n",
		Buttons: []Button{
			{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/inc_no_steal"},
		},
	}
	btnRows := Parse(non115URLWithBtn, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
	if len(btnRows) != 1 || btnRows[0].Password != "" {
		t.Fatalf("non-115 source URL ?pwd=ab12 leaked onto 115 button: %+v", btnRows)
	}

	non115URLWithBodyLink := Message{
		Text: "🎬 盗梦空间 https://example.com/item?pwd=ab12 https://115cdn.com/s/inc_inline\n" +
			"🔗 https://example.com/post?password=cd34\n" +
			"https://115cdn.com/s/inc_nextline\n",
	}
	bodyRows := Parse(non115URLWithBodyLink, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
	if len(bodyRows) != 2 || bodyRows[0].Password != "" || bodyRows[1].Password != "" {
		t.Fatalf("non-115 URL query param leaked onto body 115 links: %+v", bodyRows)
	}
}

func TestMultiWorkPureSpecButtonsDroppedAndBareTMDBURLInlineValidation(t *testing.T) {
	// P1-③: In multi-work / conflicting-TMDB / cross-media-type messages, pure-spec buttons
	// (such as "4K REMUX", "1080P 中字", "2160P HDR", "4K 网盘链接") MUST be dropped as ambiguous!
	specButtonCases := []struct {
		name string
		msg  Message
	}{
		{
			name: "two_works_body_with_4k_remux_buttons",
			msg: Message{
				Text: "1. 🎬 盗梦空间 (2010) TMDB:27205\n2. 🎬 星际穿越 (2014) TMDB:157336\n",
				Buttons: []Button{
					{Text: "4K REMUX", URL: "https://115cdn.com/s/ambig_4k"},
					{Text: "1080P 中字", URL: "https://115cdn.com/s/ambig_1080"},
				},
			},
		},
		{
			name: "conflicting_tmdb_body_with_spec_buttons",
			msg: Message{
				Text: "🎬 合集 TMDB:27205 / TMDB:99999\n",
				Buttons: []Button{
					{Text: "2160P HDR 杜比视界", URL: "https://115cdn.com/s/ambig_2160"},
					{Text: "4K 网盘链接", URL: "https://115cdn.com/s/ambig_4klink"},
				},
			},
		},
		{
			name: "cross_media_type_body_with_spec_button",
			msg: Message{
				Text: "[电影] 盗梦空间 (2010)\n\n[剧集] 三体 S01\n",
				Buttons: []Button{
					{Text: "4K REMUX", URL: "https://115cdn.com/s/ambig_cross"},
				},
			},
		},
	}
	for _, tc := range specButtonCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Parse(tc.msg, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true); len(got) != 0 {
				t.Fatalf("expected ambiguous pure-spec buttons dropped in multi-work message, got %+v", got)
			}
		})
	}

	// P1-④: Bare TMDB URL immediately preceding plain link (cleaned prefix == "") MUST preserve
	// both TMDB ID conflict validation AND movie/tv media-type namespace validation!
	// 1. Conflicting TMDB ID on movie query:
	bareConflictTMDB := Message{
		Text: "https://www.themoviedb.org/movie/99999 https://115cdn.com/s/swaaa111",
	}
	if got := Parse(bareConflictTMDB, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true); len(got) != 0 {
		t.Fatalf("bare conflicting themoviedb.org URL before plain link was not rejected: %+v", got)
	}
	// 2. Cross-media-type with SAME numeric TMDB ID (movie/108545 in tv query, tv/27205 in movie query):
	bareMovieInTV := Message{
		Text: "https://www.themoviedb.org/movie/108545 https://115cdn.com/s/swaaa111",
	}
	if got := Parse(bareMovieInTV, resources.Query{MediaType: "tv", TMDBID: 108545}, true, true); len(got) != 0 {
		t.Fatalf("bare themoviedb.org/movie/<id> leaked into TV query: %+v", got)
	}
	bareTVInMovie := Message{
		Text: "https://www.themoviedb.org/tv/27205 https://115cdn.com/s/swaaa111",
	}
	if got := Parse(bareTVInMovie, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true); len(got) != 0 {
		t.Fatalf("bare themoviedb.org/tv/<id> leaked into movie query: %+v", got)
	}
	// 3a. Two plain links on the same line after bare conflicting TMDB URL: BOTH rejected!
	bareTwoLinks := Message{
		Text: "https://www.themoviedb.org/movie/99999 https://115cdn.com/s/swaaa111 https://115cdn.com/s/swbbb222",
	}
	if got := Parse(bareTwoLinks, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true); len(got) != 0 {
		t.Fatalf("second plain link on bare conflicting TMDB URL line leaked: %+v", got)
	}
	// 3b. Same-line multi-work with distinct TMDB URLs ("TMDB/111 linkA TMDB/222 linkB"):
	//     activeLineValidation resets on the new TMDB ID so neither work pollutes the other!
	sameLineTwoTMDBs := Message{
		Text: "https://www.themoviedb.org/movie/111 https://115cdn.com/s/swaaa111 https://www.themoviedb.org/movie/222 https://115cdn.com/s/swbbb222",
	}
	only111 := Parse(sameLineTwoTMDBs, resources.Query{MediaType: "movie", TMDBID: 111}, true, true)
	if len(only111) != 1 || only111[0].URL != "https://115cdn.com/s/swaaa111" {
		t.Fatalf("expected only swaaa111 for movie/111, got %+v", only111)
	}
	only222 := Parse(sameLineTwoTMDBs, resources.Query{MediaType: "movie", TMDBID: 222}, true, true)
	if len(only222) != 1 || only222[0].URL != "https://115cdn.com/s/swbbb222" {
		t.Fatalf("expected only swbbb222 for movie/222 without TMDB:111 carryover, got %+v", only222)
	}
	if got := Parse(sameLineTwoTMDBs, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true); len(got) != 0 {
		t.Fatalf("expected 0 rows for movie/27205 on TMDB 111/222 line, got %+v", got)
	}
	// 4. Matching bare TMDB URL + plain link succeeds with zero URL leak in display fields.
	bareMatching := Message{
		Text: "https://www.themoviedb.org/movie/27205 https://115cdn.com/s/swmatch",
	}
	okRows := Parse(bareMatching, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
	if len(okRows) != 1 || okRows[0].URL != "https://115cdn.com/s/swmatch" ||
		strings.Contains(okRows[0].Title, "themoviedb") || strings.Contains(okRows[0].RawText, "themoviedb") {
		t.Fatalf("matching bare themoviedb.org URL failed or leaked URL: %+v", okRows)
	}
}

func TestMagnetWithInnerParenthesesAndPasscodeFreeGapLeftSize(t *testing.T) {
	// P1-⑥: Magnet links with inner parentheses in dn= (both bare and wrapped in outer parentheses)
	// MUST NOT truncate at ')' before &xt=urn:btih:...
	const hash1 = "0123456789abcdef0123456789abcdef01234567"
	const hash2 = "fedcba9876543210fedcba9876543210fedcba98"
	const hash3 = "1111111111111111111111111111111111111111"
	magMidParen := "magnet:?dn=Film(2024)&xt=urn:btih:" + hash1
	magWrappedMid := "magnet:?dn=Film(2024)4K&xt=urn:btih:" + hash2
	magWrappedEnd := "magnet:?xt=urn:btih:" + hash3 + "&dn=Film(2024)"

	magMsg := Message{
		Text: "资源1 " + magMidParen + "\n" +
			"资源2 (" + magWrappedMid + ")\n" +
			"资源3 (" + magWrappedEnd + "),",
	}
	magRows := Parse(magMsg, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
	if len(magRows) != 3 {
		t.Fatalf("expected all 3 magnet links with inner parentheses to parse without truncation, got %d: %+v", len(magRows), magRows)
	}
	if magRows[0].URL != magMidParen || magRows[0].Fingerprint() != "magnet:"+hash1 {
		t.Fatalf("mid-paren magnet truncated: %+v", magRows[0])
	}
	if magRows[1].URL != magWrappedMid || magRows[1].Fingerprint() != "magnet:"+hash2 ||
		strings.Contains(magRows[1].Title, "(") || strings.Contains(magRows[1].Title, ")") {
		t.Fatalf("outer-wrapped mid-paren magnet mismatch: %+v", magRows[1])
	}
	if magRows[2].URL != magWrappedEnd || magRows[2].Fingerprint() != "magnet:"+hash3 {
		t.Fatalf("outer-wrapped end-paren magnet mismatch: %+v", magRows[2])
	}

	// P2-①: Passcode-free multi-link gap with leading left-link size ("明链A 大小：12GB 剧乙 明链B")
	// assigns 12GB to left link A and pure title "剧乙" (with empty Size) to right link B!
	for _, gapExpr := range []struct {
		text     string
		wantSize string
		wantPass string
	}{
		{"https://115cdn.com/s/swaaa111 大小：12GB 剧乙 https://115cdn.com/s/swbbb222", "12GB", ""},
		{"https://115cdn.com/s/swaaa111 体积: 12.5GB 剧乙 https://115cdn.com/s/swbbb222", "12.5GB", ""},
		{"https://115cdn.com/s/swaaa111 12.5GB 剧乙 https://115cdn.com/s/swbbb222", "12.5GB", ""},
		{"https://115cdn.com/s/swaaa111 (大小：12GB) 剧乙 提取码：bb22 https://115cdn.com/s/swbbb222", "12GB", "bb22"},
	} {
		rows := Parse(Message{Text: gapExpr.text}, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true)
		if len(rows) != 2 {
			t.Fatalf("expected 2 rows for %q, got %+v", gapExpr.text, rows)
		}
		if rows[0].Size != gapExpr.wantSize || rows[0].Password != "" {
			t.Fatalf("left link A size/pass wrong for %q: %+v", gapExpr.text, rows[0])
		}
		if rows[1].Title != "剧乙" || rows[1].Size != "" || rows[1].Password != gapExpr.wantPass ||
			strings.Contains(rows[1].RawText, "12") {
			t.Fatalf("right link B polluted by left link size in %q: %+v", gapExpr.text, rows[1])
		}
	}
}

func TestUnicodeSpacePasscodesBalancedURLsFrameRateButtonsAndSameLineTMDBIsolation(t *testing.T) {
	// 1. P1-①: Full-width space \u3000, NBSP \u00a0, and zero-width chars (\u200b, \u200c, \u200d, \ufeff)
	//    around wrapped passcodes MUST be completely stripped from Title and RawText.
	unicodeCases := []struct {
		raw  string
		want string
		code string
	}{
		{"盗梦空间 pwd=[　ab12　] 4K", "盗梦空间 4K", "ab12"},
		{"盗梦空间 提取码：【\u00a0xy89\u3000】 4K", "盗梦空间 4K", "xy89"},
		{"盗梦空间 p\u200bwd=[\u3000zw\u200c34\u00a0] 1080P", "盗梦空间 1080P", "zw34"},
		{"\ufeff盗梦空间\u3000receive_code:（\u3000rc_77\u200d\u00a0）", "盗梦空间", "rc_77"},
	}
	for _, tc := range unicodeCases {
		if gotCode := extractPasscode(tc.raw); gotCode != tc.code {
			t.Fatalf("extractPasscode(%q) = %q, want %q", tc.raw, gotCode, tc.code)
		}
		if gotClean := SanitizeDisplayText(tc.raw); gotClean != tc.want {
			t.Fatalf("SanitizeDisplayText(%q) = %q, want %q", tc.raw, gotClean, tc.want)
		}
	}
	if !isPasscodeOnlyLine("pwd=[　ab12　]") || !isPasscodeOnlyLine("提取码：【\u00a0xy89\u3000】") {
		t.Fatal("Unicode-space wrapped passcode lines must be recognized as passcode-only")
	}

	// Verify anchored TextURL entity offset remapping when m.Text contains \u3000 and \u200b before entity!
	entPrefix := "🎬\u3000盗梦空间\u200b\n提取码：【\u00a0xy89\u3000】\n🔗\u3000"
	entLabel := "网盘\u3000链接"
	unicodeEntMsg := Message{
		Text: entPrefix + entLabel,
		Entities: []Entity{
			{Label: entLabel, URL: "https://115cdn.com/s/unicode_ent", Offset: len(entPrefix)},
		},
	}
	uRows := Parse(unicodeEntMsg, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
	if len(uRows) != 1 || uRows[0].Password != "xy89" || uRows[0].Title != "盗梦空间" {
		t.Fatalf("Unicode space + anchored entity parse failed: %+v", uRows)
	}
	for _, bad := range []string{"xy89", "提取码", "\u3000", "\u00a0", "\u200b"} {
		if strings.Contains(uRows[0].Title, bad) || strings.Contains(uRows[0].RawText, bad) {
			t.Fatalf("Unicode space / passcode leaked %q into Title=%q RawText=%q", bad, uRows[0].Title, uRows[0].RawText)
		}
	}

	// 2. P1-② & P2-②: Non-115 URLs with single quotes or full-width parentheses before ?pwd=ab12
	//    MUST NOT break mid-URL or bind ab12 to a single 115 button; magnets with full-width （2024）
	//    (both bare and outer-wrapped in （...）) MUST extract intact without truncating &xt=!
	for _, non115URL := range []string{
		"https://example.com/a'b?pwd=ab12",
		"https://example.com/片（2024）?pwd=ab12",
		"'https://example.com/a'b?pwd=ab12'",
		"（https://example.com/片（2024）?pwd=ab12）",
	} {
		m := Message{
			Text: "🎬 盗梦空间 (2010) TMDB:27205\n🔗 来源：" + non115URL + "\n",
			Buttons: []Button{
				{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/no_quote_paren_steal"},
			},
		}
		got := Parse(m, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
		if len(got) != 1 || got[0].Password != "" ||
			strings.Contains(got[0].Title, "ab12") || strings.Contains(got[0].RawText, "ab12") ||
			strings.Contains(got[0].Title, "pwd") || strings.Contains(got[0].RawText, "pwd") {
			t.Fatalf("non-115 URL %q leaked ?pwd=ab12 onto 115 button or display fields: %+v", non115URL, got)
		}
	}

	const fwHash1 = "0123456789abcdef0123456789abcdef01234567"
	const fwHash2 = "fedcba9876543210fedcba9876543210fedcba98"
	const fwHash3 = "2222222222222222222222222222222222222222"
	magFWBare := "magnet:?dn=影片（2024）&xt=urn:btih:" + fwHash1
	magFWWrapped := "magnet:?dn=影片（2024）&xt=urn:btih:" + fwHash2
	magFWEnd := "magnet:?xt=urn:btih:" + fwHash3 + "&dn=影片（2024）"
	fwMagMsg := Message{
		Text: "资源A " + magFWBare + "\n" +
			"资源B （" + magFWWrapped + "）。\n" +
			"资源C （" + magFWEnd + "），",
	}
	fwRows := Parse(fwMagMsg, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
	if len(fwRows) != 3 ||
		fwRows[0].URL != magFWBare || fwRows[0].Fingerprint() != "magnet:"+fwHash1 ||
		fwRows[1].URL != magFWWrapped || fwRows[1].Fingerprint() != "magnet:"+fwHash2 ||
		fwRows[2].URL != magFWEnd || fwRows[2].Fingerprint() != "magnet:"+fwHash3 {
		t.Fatalf("full-width parentheses magnet links truncated or mis-trimmed: %+v", fwRows)
	}

	// 3. P1-③: Multi-work / conflicting messages with frame-rate, bit-depth, and CJK edition spec buttons
	//    ("4K 60帧", "4K60帧", "1080P 杜比视界 10bit 中字", "2160P 120fps 菁彩HDR 国粤双语 特效字幕 无水印 未删减")
	//    MUST all be dropped as ambiguous pure-spec buttons in pure TMDB ID queries!
	multiFrameBtnMsg := Message{
		Text: "1. 🎬 盗梦空间 (2010) TMDB:27205\n2. 🎬 星际穿越 (2014) TMDB:157336\n",
		Buttons: []Button{
			{Text: "4K 60帧", URL: "https://115cdn.com/s/btn_60fps_cn"},
			{Text: "4K60帧", URL: "https://115cdn.com/s/btn_4k60_tight"},
			{Text: "1080P 杜比视界 10bit 中字", URL: "https://115cdn.com/s/btn_10bit"},
			{Text: "2160P 120fps 菁彩HDR 10位 国语配音 特效字幕 无水印 纯净版 未删减", URL: "https://115cdn.com/s/btn_full_vocab"},
		},
	}
	if got := Parse(multiFrameBtnMsg, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true); len(got) != 0 {
		t.Fatalf("expected frame-rate/bit-depth pure-spec buttons dropped in multi-work message, got %+v", got)
	}

	// 4. P1-④: Bare TMDB URL + plain link A + generic button B ("🔗 网盘链接"):
	//    message-level raw validation (tv/999) MUST be passed to button B so BOTH A and B are rejected
	//    when searching movie/27205, tv/12345, or movie/999!
	bareTMDBWithBtn := Message{
		Text: "https://www.themoviedb.org/tv/999 https://115cdn.com/s/swaaa111",
		Buttons: []Button{
			{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/swbbb222"},
		},
	}
	for _, rejectQuery := range []resources.Query{
		{MediaType: "movie", TMDBID: 27205},
		{MediaType: "tv", TMDBID: 12345},
		{MediaType: "movie", TMDBID: 999},
	} {
		if got := Parse(bareTMDBWithBtn, rejectQuery, true, true); len(got) != 0 {
			t.Fatalf("bare tv/999 + plain link A + generic button B leaked on query %+v: %+v", rejectQuery, got)
		}
	}
	if okBoth := Parse(bareTMDBWithBtn, resources.Query{MediaType: "tv", TMDBID: 999}, true, true); len(okBoth) != 2 {
		t.Fatalf("expected both A and B accepted when querying matching tv/999, got %+v", okBoth)
	}

	// 5. P2-①: Same-line multi-work isolation also holds for TextURL entities and titles:
	//    "盗梦空间 https://www.themoviedb.org/movie/111 明链A 星际穿越 https://www.themoviedb.org/movie/222 明链B"
	titledSameLine := Message{
		Text: "盗梦空间 https://www.themoviedb.org/movie/111 https://115cdn.com/s/swaaa111 星际穿越 https://www.themoviedb.org/movie/222 https://115cdn.com/s/swbbb222",
	}
	hit111 := Parse(titledSameLine, resources.Query{MediaType: "movie", TMDBID: 111}, true, true)
	hit222 := Parse(titledSameLine, resources.Query{MediaType: "movie", TMDBID: 222}, true, true)
	if len(hit111) != 1 || hit111[0].URL != "https://115cdn.com/s/swaaa111" || hit111[0].Title != "盗梦空间" {
		t.Fatalf("same-line movie/111 unexpected: %+v", hit111)
	}
	if len(hit222) != 1 || hit222[0].URL != "https://115cdn.com/s/swbbb222" || hit222[0].Title != "星际穿越" {
		t.Fatalf("same-line movie/222 unexpected: %+v", hit222)
	}

	// 6. P2-③: Per-line / per-field negation scope in Parse never swallows subsequent line's positive specs!
	fieldScopedCard := Message{
		Text: "🎬 测试片 无4K\n🏷 规格：1080P 中字\n",
		Buttons: []Button{
			{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/field_neg_1080"},
		},
	}
	fnRows := Parse(fieldScopedCard, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
	if len(fnRows) != 1 || !strings.EqualFold(fnRows[0].Quality, "1080P") {
		t.Fatalf("expected Quality=1080P when card title ends with 无4K and next line has 1080P 中字, got %+v", fnRows)
	}
}

func TestRound4StructuralInvariantsURLBoundariesPositiveButtonsAndED2KDecode(t *testing.T) {
	// 1. P1-①: Two bare links per TMDB group on the same line inherit activeLineValidation until a new TMDB work resets it.
	twoGroupsFourLinks := Message{
		Text: "https://www.themoviedb.org/movie/111 https://115cdn.com/s/g1a https://115cdn.com/s/g1b " +
			"https://www.themoviedb.org/movie/222 https://115cdn.com/s/g2a https://115cdn.com/s/g2b",
	}
	g1Rows := Parse(twoGroupsFourLinks, resources.Query{MediaType: "movie", TMDBID: 111}, true, true)
	g2Rows := Parse(twoGroupsFourLinks, resources.Query{MediaType: "movie", TMDBID: 222}, true, true)
	if len(g1Rows) != 2 || g1Rows[0].URL != "https://115cdn.com/s/g1a" || g1Rows[1].URL != "https://115cdn.com/s/g1b" {
		t.Fatalf("expected [g1a, g1b] for movie/111, got %+v", g1Rows)
	}
	if len(g2Rows) != 2 || g2Rows[0].URL != "https://115cdn.com/s/g2a" || g2Rows[1].URL != "https://115cdn.com/s/g2b" {
		t.Fatalf("expected [g2a, g2b] for movie/222, got %+v", g2Rows)
	}
	if other := Parse(twoGroupsFourLinks, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true); len(other) != 0 {
		t.Fatalf("expected 0 items for movie/27205, got %+v", other)
	}

	// 2. P1-②: URL scanner stops at unbalanced full-width punctuation, chain-external passcode labels, and adjacent URLs.
	for _, cardText := range []string{
		"片名：影片 https://example.test/x，提取码：【　ab12　】",
		"片名：影片 https://example.test/x提取码：【　ab12　】",
		"https://example.test/x，片名：影片，提取码：【　ab12　】",
	} {
		m := Message{
			Text:    cardText,
			Buttons: []Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/url_punct_btn"}},
		}
		rows := Parse(m, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
		if len(rows) != 1 || rows[0].Title != "影片" || rows[0].Password != "ab12" {
			t.Fatalf("card %q unexpected parse result: %+v", cardText, rows)
		}
		for _, bad := range []string{"ab12", "提取码", "https://", "example.test"} {
			if strings.Contains(rows[0].Title, bad) || strings.Contains(rows[0].RawText, bad) {
				t.Fatalf("card %q leaked %q into Title=%q RawText=%q", cardText, bad, rows[0].Title, rows[0].RawText)
			}
		}
	}

	for _, gluedLinks := range []string{
		"影片 https://example.test/x，https://115cdn.com/s/swaaa111",
		"影片 https://example.test/x,https://115cdn.com/s/swaaa111",
		"影片 https://example.test/xhttps://115cdn.com/s/swaaa111",
	} {
		rows := Parse(Message{Text: gluedLinks}, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
		if len(rows) != 1 || rows[0].URL != "https://115cdn.com/s/swaaa111" || rows[0].Title != "影片" {
			t.Fatalf("glued URL line %q failed to extract 115 link cleanly: %+v", gluedLinks, rows)
		}
	}

	// 3. P1-③: Multi-work messages require positive work attribution on buttons!
	multiBody := "1. 📺 目标剧 S01 TMDB:12345\n2. 📺 其他剧 S01 TMDB:99999\n"
	ambigMultiMsg := Message{
		Text: multiBody,
		Buttons: []Button{
			{Text: "4K 60帧版", URL: "https://115cdn.com/s/btn_60fps_ed"},
			{Text: "备用高速线路", URL: "https://115cdn.com/s/btn_fast_route"},
			{Text: "线路二", URL: "https://115cdn.com/s/btn_route2"},
			{Text: "备用盘", URL: "https://115cdn.com/s/btn_backup"},
			{Text: "其他剧 S01 4K", URL: "https://115cdn.com/s/btn_other_title"},
		},
	}
	if got := Parse(ambigMultiMsg, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true); len(got) != 0 {
		t.Fatalf("multi-work buttons without positive TMDB:12345 attribution leaked in pure ID query: %+v", got)
	}

	// Button carrying explicit matching TMDB:12345 (with no conflicting TMDB/mediaType) IS allowed in pure ID query.
	posIDMultiMsg := Message{
		Text: multiBody,
		Buttons: []Button{
			{Text: "4K 60帧版", URL: "https://115cdn.com/s/btn_drop1"},
			{Text: "备用高速线路", URL: "https://115cdn.com/s/btn_drop2"},
			{Text: "目标剧 TMDB:12345 4K", URL: "https://115cdn.com/s/btn_keep_id"},
			{Text: "其他剧 TMDB:99999 4K", URL: "https://115cdn.com/s/btn_drop_other_id"},
		},
	}
	gotPosID := Parse(posIDMultiMsg, resources.Query{MediaType: "tv", TMDBID: 12345}, true, true)
	if len(gotPosID) != 1 || gotPosID[0].URL != "https://115cdn.com/s/btn_keep_id" {
		t.Fatalf("expected only positively attributed TMDB:12345 button in pure ID query, got %+v", gotPosID)
	}

	// Button carrying matching q.Title (with no conflicting TMDB/mediaType) IS allowed when q.Title != "".
	posTitleMultiMsg := Message{
		Text: multiBody,
		Buttons: []Button{
			{Text: "4K 60帧版", URL: "https://115cdn.com/s/btn_drop_spec"},
			{Text: "备用高速线路", URL: "https://115cdn.com/s/btn_drop_route"},
			{Text: "目标剧 S01 4K 60帧版", URL: "https://115cdn.com/s/btn_keep_title"},
			{Text: "其他剧 S01 1080P", URL: "https://115cdn.com/s/btn_drop_other"},
		},
	}
	gotPosTitle := Parse(posTitleMultiMsg, resources.Query{Title: "目标剧", MediaType: "tv", TMDBID: 12345}, true, true)
	if len(gotPosTitle) != 1 || gotPosTitle[0].URL != "https://115cdn.com/s/btn_keep_title" {
		t.Fatalf("expected only positively title-matched button when q.Title is set, got %+v", gotPosTitle)
	}

	// 4. P2-①: ED2K structural grammar extracts filenames with spaces & parentheses in both parse.go and gogram.go!
	const ed2kHex = "0123456789abcdef0123456789abcdef"
	const ed2kHex2 = "fedcba9876543210fedcba9876543210"
	ed2kWithSpaces := "ed2k://|file|Film Name (2024).mkv|1048576|" + ed2kHex + "|/"
	ed2kWithSpaces2 := "ed2k://|file|Sequel Name (2025).mkv|2097152|" + ed2kHex2 + "|/"
	spaceED2KRows := Parse(Message{Text: "🎬 电影资源\n" + ed2kWithSpaces}, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
	if len(spaceED2KRows) != 1 || spaceED2KRows[0].Kind != "ed2k" || spaceED2KRows[0].Title != "Film Name (2024).mkv" {
		t.Fatalf("ED2K link with spaces in filename failed to parse: %+v", spaceED2KRows)
	}
	sameLineSpaceED2K := Parse(Message{
		Text: "https://www.themoviedb.org/movie/111 " + ed2kWithSpaces + " https://www.themoviedb.org/movie/222 " + ed2kWithSpaces2,
	}, resources.Query{MediaType: "movie", TMDBID: 222}, true, true)
	if len(sameLineSpaceED2K) != 1 || sameLineSpaceED2K[0].Title != "Sequel Name (2025).mkv" {
		t.Fatalf("same-line two ED2K links with spaces failed to split cleanly: %+v", sameLineSpaceED2K)
	}
	// Verify gogram.go snapshotMessage / findReply also accepts ED2K URLs with spaces in KeyboardButtonURL and MessageEntityTextURL!
	const botID int64 = 999
	tgMsg := &tg.MessageObj{
		ID:      105,
		Message: "点击下载",
		PeerID:  &tg.PeerUser{UserID: botID},
		FromID:  &tg.PeerUser{UserID: botID},
		Entities: []tg.MessageEntity{
			&tg.MessageEntityTextURL{Offset: 0, Length: 4, URL: ed2kWithSpaces},
		},
		ReplyMarkup: &tg.ReplyInlineMarkup{
			Rows: []*tg.KeyboardButtonRow{{Buttons: []tg.KeyboardButton{
				&tg.KeyboardButtonURL{Text: "电驴直链", URL: ed2kWithSpaces},
			}}},
		},
	}
	snap, ok := findReply([]tg.Message{tgMsg}, botID, 100, nil)
	if !ok || len(snap.Entities) != 1 || snap.Entities[0].URL != ed2kWithSpaces ||
		len(snap.Buttons) != 1 || snap.Buttons[0].URL != ed2kWithSpaces {
		t.Fatalf("gogram snapshotMessage dropped ED2K URL with spaces: ok=%v snap=%+v", ok, snap)
	}

	// 5. P2-②: Single ED2K with percent-encoded passcode in filename ("Film.pwd=[%20ab12%20].mkv")
	//    and magnet with encoded passcode in dn= MUST have Candidate.Title and Candidate.RawText sanitized in aiying.Parse!
	ed2kEncodedPwd := "ed2k://|file|Film.pwd=[%20ab12%20].mkv|1024|" + ed2kHex + "|/"
	magEncodedPwd := "magnet:?dn=Film.pwd%3D%5B%20cd34%20%5D.2160p&xt=urn:btih:0123456789abcdef0123456789abcdef01234567"
	decRows := Parse(Message{Text: ed2kEncodedPwd + "\n" + magEncodedPwd}, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
	if len(decRows) != 2 {
		t.Fatalf("expected 2 candidates (ed2k + magnet), got %+v", decRows)
	}
	for _, r := range decRows {
		for _, secret := range []string{"ab12", "cd34", "pwd"} {
			if strings.Contains(strings.ToLower(r.Title), secret) || strings.Contains(strings.ToLower(r.RawText), secret) {
				t.Fatalf("aiying.Parse returned unsanitized decoded secret %q in Candidate: %+v", secret, r)
			}
		}
	}
	if decRows[0].Title != "Film.mkv" {
		t.Fatalf("expected sanitized ED2K Candidate.Title='Film.mkv', got %q", decRows[0].Title)
	}
}

func TestRound5ColonlessPasscodeQueryPwdExactButtonTitleMagnetTrackerGlued115AndAICH(t *testing.T) {
	// 1. P1-①: Out-of-URL Chinese passcode label WITHOUT colon ("片名：影片 https://example.test/x提取码 ab12")
	//    terminates URL scan before "提取码" and removes "提取码 ab12" completely from Title and RawText.
	noColonCard := Message{
		Text:    "片名：影片 https://example.test/x提取码 ab12",
		Buttons: []Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/r5_nocolon"}},
	}
	ncRows := Parse(noColonCard, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
	if len(ncRows) != 1 || ncRows[0].Title != "影片" || ncRows[0].Password != "ab12" {
		t.Fatalf("colon-less passcode after URL failed: %+v", ncRows)
	}
	for _, secret := range []string{"ab12", "提取码", "example.test", "https://"} {
		if strings.Contains(ncRows[0].Title, secret) || strings.Contains(ncRows[0].RawText, secret) {
			t.Fatalf("colon-less passcode leaked %q into Title=%q RawText=%q", secret, ncRows[0].Title, ncRows[0].RawText)
		}
	}

	// 2. P1-②: English query parameter values containing pwd= / password= / receive_code=
	//    (e.g. "https://example.test/x?note=pwd=ab12") MUST NEVER split mid-URL or bind ab12 to a 115 button!
	for _, non115QueryURL := range []string{
		"https://example.test/x?note=pwd=ab12",
		"https://example.test/x?redirect=https://other.test/p?password=cd34",
		"https://example.test/x?meta=receive_code=ef56",
	} {
		msg := Message{
			Text:    "🎬 盗梦空间 (2010) TMDB:27205\n🔗 来源：" + non115QueryURL,
			Buttons: []Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/r5_no_pwd_split"}},
		}
		got := Parse(msg, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
		if len(got) != 1 || got[0].Password != "" {
			t.Fatalf("URL %q split at English pwd=/password=/receive_code= and leaked passcode onto 115 button: %+v", non115QueryURL, got)
		}
		for _, secret := range []string{"ab12", "cd34", "ef56", "pwd", "password", "receive_code"} {
			if strings.Contains(got[0].Title, secret) || strings.Contains(got[0].RawText, secret) {
				t.Fatalf("URL %q leaked %q into display fields: %+v", non115QueryURL, secret, got[0])
			}
		}
	}

	// 3. P1-③: Multi-work body ("流浪地球 TMDB:111" + "流浪地球2 TMDB:222") + ID-less button "流浪地球2 4K":
	//    exact normalized work-title comparison REJECTS searching "流浪地球" and HITS searching "流浪地球2"!
	wanderingMulti := Message{
		Text: "1. 🎬 流浪地球 (2019) TMDB:111\n2. 🎬 流浪地球2 (2023) TMDB:222\n",
		Buttons: []Button{
			{Text: "流浪地球2 4K", URL: "https://115cdn.com/s/wandering_earth_2"},
		},
	}
	if leak1 := Parse(wanderingMulti, resources.Query{Title: "流浪地球", MediaType: "movie", TMDBID: 111}, true, true); len(leak1) != 0 {
		t.Fatalf("button '流浪地球2 4K' wrongly matched query Title='流浪地球' via substring: %+v", leak1)
	}
	hit2 := Parse(wanderingMulti, resources.Query{Title: "流浪地球2", MediaType: "movie", TMDBID: 222}, true, true)
	if len(hit2) != 1 || hit2[0].URL != "https://115cdn.com/s/wandering_earth_2" {
		t.Fatalf("button '流浪地球2 4K' failed to match exact query Title='流浪地球2': %+v", hit2)
	}

	// 4. P2-①: Magnet link with tr=https://... (or tr=http://...) tracker parameter BEFORE &xt=urn:btih:...
	//    MUST NOT truncate at https:// and MUST preserve both tracker and trailing xt!
	const magHash = "0123456789abcdef0123456789abcdef01234567"
	magWithTracker := "magnet:?tr=https://tracker.test/announce&xt=urn:btih:" + magHash
	magRows := Parse(Message{Text: "流浪地球 " + magWithTracker}, resources.Query{MediaType: "movie", TMDBID: 111}, true, true)
	if len(magRows) != 1 || magRows[0].URL != magWithTracker || magRows[0].Fingerprint() != "magnet:"+magHash ||
		!strings.Contains(magRows[0].URL, "tr=https://tracker.test/announce") {
		t.Fatalf("magnet link with tr=https://... truncated: %+v", magRows)
	}

	// 5. P2-②: Adjacent glued 115 share links ("https://115cdn.com/s/aaahttps://115cdn.com/s/bbb")
	//    split before the second protocol header so BOTH aaa and bbb are extracted intact!
	glued115 := Parse(Message{Text: "https://115cdn.com/s/aaahttps://115cdn.com/s/bbb"}, resources.Query{MediaType: "movie", TMDBID: 111}, true, true)
	if len(glued115) != 2 ||
		glued115[0].URL != "https://115cdn.com/s/aaa" ||
		glued115[1].URL != "https://115cdn.com/s/bbb" {
		t.Fatalf("glued 115 links failed to split into [aaa, bbb]: %+v", glued115)
	}

	// 6. P2-③: Strict RFC 4648 Base32 validation for ED2K h= AICH hash (A-Z and 2-7 only; rejects 0/1/8/9).
	const md4Hex = "0123456789abcdef0123456789abcdef"
	badAICH := "ed2k://|file|Film.2024.mkv|1048576|" + md4Hex + "|h=00000000000000000000000000000000|/"
	goodAICH := "ed2k://|file|Film.2024.mkv|1048576|" + md4Hex + "|h=ABCDEFGHIJKLMNOPQRSTUVWXYZ234567|/"
	if gotBad := Parse(Message{Text: badAICH}, resources.Query{MediaType: "movie", TMDBID: 111}, true, true); len(gotBad) != 0 {
		t.Fatalf("invalid non-Base32 AICH h=0000... was not rejected: %+v", gotBad)
	}
	gotGood := Parse(Message{Text: goodAICH}, resources.Query{MediaType: "movie", TMDBID: 111}, true, true)
	if len(gotGood) != 1 || !strings.HasSuffix(gotGood[0].URL, "|h=ABCDEFGHIJKLMNOPQRSTUVWXYZ234567|/") {
		t.Fatalf("valid RFC 4648 Base32 AICH was not preserved: %+v", gotGood)
	}
}

func TestRound6InQueryPasscodeGateMoviePartSequelButtonsStrictASCIIBase32AndED2KPartHashes(t *testing.T) {
	// 1. P1-①: Out-of-URL (!inQuery) bracket-glued Chinese passcode ("密码【　ab12　】") and comma-glued
	//    passcode (",pwd=[ ab12 ]") terminate URL scan before the passcode and leave ZERO ab12 in Title/RawText!
	for _, cardText := range []string{
		"片名：影片 https://example.test/x密码【　ab12　】",
		"片名：影片 https://example.test/x,pwd=[ ab12 ]",
	} {
		m := Message{
			Text:    cardText,
			Buttons: []Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/r6_outofquery"}},
		}
		rows := Parse(m, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
		if len(rows) != 1 || rows[0].Title != "影片" || rows[0].Password != "ab12" {
			t.Fatalf("card %q unexpected parse result: %+v", cardText, rows)
		}
		for _, secret := range []string{"ab12", "密码", "pwd", "example.test", "https://"} {
			if strings.Contains(rows[0].Title, secret) || strings.Contains(rows[0].RawText, secret) {
				t.Fatalf("card %q leaked %q into Title=%q RawText=%q", cardText, secret, rows[0].Title, rows[0].RawText)
			}
		}
	}

	// 2. P1-②: Inside URL query string (inQuery after '?'), "https://example.test/x?note=提取码=ab12"
	//    MUST NEVER split at 提取码= or bind ab12 to a single 115 button!
	for _, queryURL := range []string{
		"https://example.test/x?note=提取码=ab12",
		"https://example.test/x?note=密码【ab12】",
		"https://example.test/x?a=1,pwd=ab12",
	} {
		m := Message{
			Text:    "🎬 盗梦空间 (2010) TMDB:27205\n🔗 来源：" + queryURL,
			Buttons: []Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/r6_inquery_115"}},
		}
		rows := Parse(m, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
		if len(rows) != 1 || rows[0].Password != "" {
			t.Fatalf("in-query URL %q split and bound ab12 to 115 button: %+v", queryURL, rows)
		}
		for _, secret := range []string{"ab12", "提取码", "密码", "pwd"} {
			if strings.Contains(rows[0].Title, secret) || strings.Contains(rows[0].RawText, secret) {
				t.Fatalf("in-query URL %q leaked %q into Title=%q RawText=%q", queryURL, secret, rows[0].Title, rows[0].RawText)
			}
		}
	}

	// 3. P1-③: Multi-work body ("Dune TMDB:111" + "Dune Part 2 TMDB:222") + ID-less button "Dune Part 2 4K":
	//    "Part 2" MUST NOT be stripped as an episode sub-item — searching "Dune" rejects, searching "Dune Part 2" hits!
	duneMulti := Message{
		Text: "1. 🎬 Dune (2021) TMDB:111\n2. 🎬 Dune Part 2 (2024) TMDB:222\n",
		Buttons: []Button{
			{Text: "Dune Part 2 4K", URL: "https://115cdn.com/s/dune_part_2_btn"},
		},
	}
	if dune1Leak := Parse(duneMulti, resources.Query{Title: "Dune", MediaType: "movie", TMDBID: 111}, true, true); len(dune1Leak) != 0 {
		t.Fatalf("button 'Dune Part 2 4K' stripped 'Part 2' and wrongly matched 'Dune': %+v", dune1Leak)
	}
	dune2Hit := Parse(duneMulti, resources.Query{Title: "Dune Part 2", MediaType: "movie", TMDBID: 222}, true, true)
	if len(dune2Hit) != 1 || dune2Hit[0].URL != "https://115cdn.com/s/dune_part_2_btn" {
		t.Fatalf("button 'Dune Part 2 4K' failed to match 'Dune Part 2': %+v", dune2Hit)
	}
	// Also verify Chinese "第2部" / Roman numeral "II" sequel buttons stay distinct from part 1!
	cnPartMulti := Message{
		Text: "1. 🎬 沙丘 TMDB:111\n2. 🎬 沙丘 第2部 TMDB:222\n",
		Buttons: []Button{
			{Text: "沙丘 第2部 4K", URL: "https://115cdn.com/s/dune_cn_p2"},
		},
	}
	if cnLeak := Parse(cnPartMulti, resources.Query{Title: "沙丘", MediaType: "movie", TMDBID: 111}, true, true); len(cnLeak) != 0 {
		t.Fatalf("button '沙丘 第2部 4K' wrongly matched '沙丘': %+v", cnLeak)
	}
	if cnHit := Parse(cnPartMulti, resources.Query{Title: "沙丘 第2部", MediaType: "movie", TMDBID: 222}, true, true); len(cnHit) != 1 {
		t.Fatalf("button '沙丘 第2部 4K' failed to match '沙丘 第2部': %+v", cnHit)
	}

	// 4. P2-①: Strict pure-ASCII Base32 validation rejects Unicode Kelvin sign 'K' (\u212A), long-s 'ſ' (\u017F), and 32 '0's!
	const md4Hex = "0123456789abcdef0123456789abcdef"
	kelvinAICH := "ed2k://|file|Dune.2024.mkv|1048576|" + md4Hex + "|h=\u212aBCDEFGHIJKLMNOPQRSTUVWXYZ234567|/"
	longSAICH := "ed2k://|file|Dune.2024.mkv|1048576|" + md4Hex + "|h=\u017fBCDEFGHIJKLMNOPQRSTUVWXYZ234567|/"
	zeroAICH := "ed2k://|file|Dune.2024.mkv|1048576|" + md4Hex + "|h=00000000000000000000000000000000|/"
	for _, badED2K := range []string{kelvinAICH, longSAICH, zeroAICH} {
		if got := Parse(Message{Text: badED2K}, resources.Query{MediaType: "movie", TMDBID: 222}, true, true); len(got) != 0 {
			t.Fatalf("invalid non-ASCII/non-Base32 ED2K AICH %q was not rejected: %+v", badED2K, got)
		}
	}

	// 5. P2-②: ED2K links carrying both p=<32hex>:<32hex> part-hash lists and valid ASCII Base32 h=<32base32>
	//    (in either p|h or h|p order, plus optional s= / sources,) parse and retain extensions intact!
	const p1 = "11111111111111111111111111111111"
	const p2 = "abcdef0123456789abcdef0123456789"
	const validH = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	ed2kPH := "ed2k://|file|Dune Part 2 (2024).mkv|20971520|" + md4Hex + "|p=" + p1 + ":" + p2 + "|h=" + validH + "|/"
	ed2kHP := "ed2k://|file|Dune Part 2 (2024).mkv|20971520|" + md4Hex + "|h=" + strings.ToLower(validH) + "|p=" + p1 + ":" + p2 + "|s=https://mirror.test/dune2.mkv|/"

	phRows := Parse(Message{Text: ed2kPH}, resources.Query{MediaType: "movie", TMDBID: 222}, true, true)
	if len(phRows) != 1 || phRows[0].Title != "Dune Part 2 (2024).mkv" ||
		!strings.Contains(phRows[0].URL, "|p="+strings.ToUpper(p1)+":"+strings.ToUpper(p2)+"|h="+validH+"|/") {
		t.Fatalf("ED2K with p= + h= failed to parse or lost extensions: %+v", phRows)
	}
	hpRows := Parse(Message{Text: ed2kHP}, resources.Query{MediaType: "movie", TMDBID: 222}, true, true)
	if len(hpRows) != 1 || !strings.Contains(hpRows[0].URL, "|h="+validH+"|p="+strings.ToUpper(p1)+":"+strings.ToUpper(p2)+"|s=https://mirror.test/dune2.mkv|/") {
		t.Fatalf("ED2K with h= + p= + s= failed to parse or lost extensions: %+v", hpRows)
	}
}

func TestRound7PostQueryOutOfURLPasscodeDiscAndTVPartButtonsAndStrictED2KSources(t *testing.T) {
	// 1. P1: Out-of-URL passcode glued right after a '?' query value ("?ref=1提取码 ab12",
	//    "?ref=1密码【　ab12　】", "?ref=1,pwd=[ ab12 ]") breaks URL scanning before the passcode
	//    keyword and removes "ab12" completely from Title and RawText!
	for _, cardText := range []string{
		"片名：影片 https://example.test/x?ref=1提取码 ab12",
		"片名：影片 https://example.test/x?ref=1密码【　ab12　】",
		"片名：影片 https://example.test/x?ref=1,pwd=[ ab12 ]",
	} {
		m := Message{
			Text:    cardText,
			Buttons: []Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/r7_postquery_out"}},
		}
		rows := Parse(m, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
		if len(rows) != 1 || rows[0].Title != "影片" || rows[0].Password != "ab12" {
			t.Fatalf("card %q unexpected parse result: %+v", cardText, rows)
		}
		for _, secret := range []string{"ab12", "提取码", "密码", "pwd", "example.test", "https://", "ref=1"} {
			if strings.Contains(rows[0].Title, secret) || strings.Contains(rows[0].RawText, secret) {
				t.Fatalf("card %q leaked %q into Title=%q RawText=%q", cardText, secret, rows[0].Title, rows[0].RawText)
			}
		}
	}

	// 2. P1 anti-regression: In-query values ("?note=提取码=ab12", "?note=pwd=ab12",
	//    "?note=pwd=[ ab12 ]", "?note=提取码=[ ab12 ]") with a single 115 button MUST have
	//    Password == "" (never bound to the 115 button) AND zero "ab12" in Title / RawText!
	for _, inQueryCard := range []string{
		"片名：影片 https://example.test/x?note=提取码=ab12",
		"片名：影片 https://example.test/x?note=pwd=ab12",
		"片名：影片 https://example.test/x?note=pwd=[ ab12 ]",
		"片名：影片 https://example.test/x?note=提取码=[ ab12 ]",
		"片名：影片 https://example.test/x?note=pwd=[ ab12 ]&tag=v1",
	} {
		m := Message{
			Text:    inQueryCard,
			Buttons: []Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/r7_inquery_safe"}},
		}
		rows := Parse(m, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
		if len(rows) != 1 || rows[0].Title != "影片" || rows[0].Password != "" {
			t.Fatalf("in-query card %q bound passcode or mangled title: %+v", inQueryCard, rows)
		}
		for _, secret := range []string{"ab12", "提取码", "pwd", "example.test", "https://", "tag=v1"} {
			if strings.Contains(rows[0].Title, secret) || strings.Contains(rows[0].RawText, secret) {
				t.Fatalf("in-query card %q leaked %q into Title=%q RawText=%q", inQueryCard, secret, rows[0].Title, rows[0].RawText)
			}
		}
	}

	// 3. P2 (button media-type disc & TV Part/Vol disambiguation):
	//    (a) Multi-TV body + "目标剧 S01E02 Disc 2 4K" (and "第2碟" / TV fallback "Part 2") matches "目标剧"!
	multiTVBody := "1. 📺 目标剧 S01 TMDB:12345\n2. 📺 其他剧 S01 TMDB:99999\n"
	tvDiscMsg := Message{
		Text: multiTVBody,
		Buttons: []Button{
			{Text: "目标剧 S01E02 Disc 2 4K", URL: "https://115cdn.com/s/tv_disc2_hit"},
			{Text: "目标剧 S01 第2碟 1080P", URL: "https://115cdn.com/s/tv_cndisc2_hit"},
			{Text: "目标剧 S01 Part 2 4K", URL: "https://115cdn.com/s/tv_part2_fallback_hit"},
			{Text: "其他剧 S01 Disc 1 4K", URL: "https://115cdn.com/s/tv_other_drop"},
		},
	}
	gotTVDisc := Parse(tvDiscMsg, resources.Query{Title: "目标剧", MediaType: "tv", TMDBID: 12345}, true, true)
	if len(gotTVDisc) != 3 ||
		gotTVDisc[0].URL != "https://115cdn.com/s/tv_disc2_hit" ||
		gotTVDisc[1].URL != "https://115cdn.com/s/tv_cndisc2_hit" ||
		gotTVDisc[2].URL != "https://115cdn.com/s/tv_part2_fallback_hit" {
		t.Fatalf("multi-TV disc/part buttons failed to match '目标剧': %+v", gotTVDisc)
	}

	//    (b) When multi-TV block titles themselves distinguish works by Part/Vol ("某剧 TMDB:111" vs "某剧 Part 2 TMDB:222"),
	//        "某剧 Part 2 4K" MUST NOT fall back to match "某剧"!
	splitCourTV := Message{
		Text: "1. 📺 某剧 TMDB:111\n2. 📺 某剧 Part 2 TMDB:222\n",
		Buttons: []Button{
			{Text: "某剧 Part 2 4K", URL: "https://115cdn.com/s/tv_cour_part2"},
		},
	}
	if leakCour := Parse(splitCourTV, resources.Query{Title: "某剧", MediaType: "tv", TMDBID: 111}, true, true); len(leakCour) != 0 {
		t.Fatalf("split-cour TV button '某剧 Part 2 4K' wrongly matched '某剧': %+v", leakCour)
	}
	if hitCour := Parse(splitCourTV, resources.Query{Title: "某剧 Part 2", MediaType: "tv", TMDBID: 222}, true, true); len(hitCour) != 1 {
		t.Fatalf("split-cour TV button '某剧 Part 2 4K' failed to match '某剧 Part 2': %+v", hitCour)
	}

	//    (c) Movie anti-regression: "Dune Part 2 4K" rejects "Dune" and hits "Dune Part 2"!
	duneMulti := Message{
		Text:    "1. 🎬 Dune (2021) TMDB:111\n2. 🎬 Dune Part 2 (2024) TMDB:222\n",
		Buttons: []Button{{Text: "Dune Part 2 4K", URL: "https://115cdn.com/s/r7_dune_p2"}},
	}
	if leakDune := Parse(duneMulti, resources.Query{Title: "Dune", MediaType: "movie", TMDBID: 111}, true, true); len(leakDune) != 0 {
		t.Fatalf("movie button 'Dune Part 2 4K' wrongly matched 'Dune': %+v", leakDune)
	}
	if hitDune2 := Parse(duneMulti, resources.Query{Title: "Dune Part 2", MediaType: "movie", TMDBID: 222}, true, true); len(hitDune2) != 1 {
		t.Fatalf("movie button 'Dune Part 2 4K' failed to match 'Dune Part 2': %+v", hitDune2)
	}

	// 4. P2 (strict ED2K s= HTTP(S) webseed & sources, host:port validation without prefix truncation):
	const md4Hex = "0123456789abcdef0123456789abcdef"
	const p1 = "11111111111111111111111111111111"
	const p2 = "abcdef0123456789abcdef0123456789"
	const validH = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"

	for _, badExt := range []string{
		"|sources,,|/",
		"|sources,|/",
		"|sources,192.0.2.1:4662,|/",
		"|sources,:4662|/",
		"|sources,192.0.2.1:0|/",
		"|sources,192.0.2.1:70000|/",
		"|sources,notahost|/",
		"|/|sources,,|/",
		"|/|sources,|/",
		"|/|sources,192.0.2.1:4662,|/",
		"|/|sources,:4662|/",
		"|/|sources,192.0.2.1:0|/",
		"|/|sources,192.0.2.1:70000|/",
		"|/|sources,notahost|/",
		"|s=?|/",
		"|s=http://|/",
		"|s=https:///a|/",
		"|s=ftp://example.test/F.mkv|/",
		"|s=https://example.test:0/F.mkv|/",
		"|s=https://example.test:70000/F.mkv|/",
		"|s=https://example..test/F.mkv|/",
	} {
		badLink := "ed2k://|file|F.mkv|1024|" + md4Hex + badExt
		if got := Parse(Message{Text: badLink}, resources.Query{MediaType: "movie", TMDBID: 222}, true, true); len(got) != 0 {
			t.Fatalf("invalid ED2K link %q was not rejected (or truncated to prefix): %+v", badLink, got)
		}
	}

	validWebSeedAndSources := "ed2k://|file|F.mkv|1048576|" + md4Hex +
		"|p=" + p1 + ":" + p2 +
		"|h=" + validH +
		"|s=https://example.test/F.mkv" +
		"|sources,192.0.2.1:4662,node.example.test:4662|/"
	gotValid := Parse(Message{Text: validWebSeedAndSources}, resources.Query{MediaType: "movie", TMDBID: 222}, true, true)
	if len(gotValid) != 1 ||
		!strings.Contains(gotValid[0].URL, "|p="+strings.ToUpper(p1)+":"+strings.ToUpper(p2)) ||
		!strings.Contains(gotValid[0].URL, "|h="+validH) ||
		!strings.Contains(gotValid[0].URL, "|s=https://example.test/F.mkv") ||
		!strings.Contains(gotValid[0].URL, "|sources,192.0.2.1:4662,node.example.test:4662|/") {
		t.Fatalf("valid ED2K link with p=, h=, s=, and sources, failed to parse intact: %+v", gotValid)
	}

	validSlashSources := "ed2k://|file|F.mkv|1048576|" + md4Hex + "|h=" + validH + "|/|sources,192.0.2.1:4662,node.example.test:4662|/"
	gotSlashSources := Parse(Message{Text: validSlashSources}, resources.Query{MediaType: "movie", TMDBID: 222}, true, true)
	if len(gotSlashSources) != 1 || !strings.HasSuffix(gotSlashSources[0].URL, "|/|sources,192.0.2.1:4662,node.example.test:4662|/") {
		t.Fatalf("valid ED2K link with |/|sources,...|/ failed to parse intact: %+v", gotSlashSources)
	}
}

func TestRound8PasscodeSchemeGuardAndPerBaseTitleTVPartFallback(t *testing.T) {
	// 1. P1: Protect URL protocol headers (https://, http://, tg://, ed2k://, magnet:?) from
	//    being consumed as passcode tokens after "无需密码" / "免提取码" / "无密码" / "密码：".
	const btih = "0123456789abcdef0123456789abcdef01234567"
	for _, cardText := range []string{
		"片名：影片 无需密码 https://example.test/x?key=ab12",
		"片名：影片 免提取码 https://example.test/x?key=ab12",
		"片名：影片 密码：https://example.test/x?key=ab12",
		"片名：影片 无密码 magnet:?xt=urn:btih:" + btih,
	} {
		m := Message{
			Text:    cardText,
			Buttons: []Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/r8_scheme_guard"}},
		}
		rows := Parse(m, resources.Query{MediaType: "movie", TMDBID: 27205}, true, false)
		if len(rows) != 1 || rows[0].Password != "" {
			t.Fatalf("card %q unexpected parse result (expected 1 row with empty Password): %+v", cardText, rows)
		}
		if !strings.Contains(rows[0].Title, "影片") {
			t.Fatalf("card %q lost main title '影片': %+v", cardText, rows[0])
		}
		for _, forbidden := range []string{"example.test", "://", ":?", "ab12", "magnet", "btih", btih, "https", "http"} {
			if strings.Contains(strings.ToLower(rows[0].Title), forbidden) || strings.Contains(strings.ToLower(rows[0].RawText), forbidden) {
				t.Fatalf("card %q leaked %q into Title=%q RawText=%q", cardText, forbidden, rows[0].Title, rows[0].RawText)
			}
		}
	}
	// Combined case on one line: rejected "无需密码 https://..." followed by real post-query "提取码 ab12"
	// verifies monotonic offset progression still strips and extracts the later real passcode!
	combinedMsg := Message{
		Text:    "片名：影片 无需密码 https://example.test/x?ref=1提取码 ab12",
		Buttons: []Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/r8_combined"}},
	}
	combRows := Parse(combinedMsg, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
	if len(combRows) != 1 || combRows[0].Password != "ab12" {
		t.Fatalf("combined negated-URL + real post-query passcode failed: %+v", combRows)
	}
	for _, forbidden := range []string{"example.test", "://", "ab12", "提取码", "ref=1"} {
		if strings.Contains(combRows[0].Title, forbidden) || strings.Contains(combRows[0].RawText, forbidden) {
			t.Fatalf("combined message leaked %q into Title=%q RawText=%q", forbidden, combRows[0].Title, combRows[0].RawText)
		}
	}

	// 2. P2: Per-base-title TV Part/Vol conflict check!
	//    (a) Unrelated block "其他剧 Part 2 S01 TMDB:99999" having "Part 2" MUST NOT block
	//        TV fallback for "目标剧": button "目标剧 S01 Part 2 4K" MUST match "目标剧" (tv 12345)!
	unrelatedPartMsg := Message{
		Text: "1. 📺 目标剧 S01 TMDB:12345\n2. 📺 其他剧 Part 2 S01 TMDB:99999\n",
		Buttons: []Button{
			{Text: "目标剧 S01 Part 2 4K", URL: "https://115cdn.com/s/r8_target_part2_hit"},
			{Text: "其他剧 S01 Part 2 4K", URL: "https://115cdn.com/s/r8_other_part2_drop"},
		},
	}
	gotUnrelated := Parse(unrelatedPartMsg, resources.Query{Title: "目标剧", MediaType: "tv", TMDBID: 12345}, true, true)
	if len(gotUnrelated) != 1 || gotUnrelated[0].URL != "https://115cdn.com/s/r8_target_part2_hit" {
		t.Fatalf("unrelated block 'Part 2' falsely disabled TV Part fallback for '目标剧': %+v", gotUnrelated)
	}

	//    (b) Contrast: when blocks sharing base title "目标剧" distinguish works via Part/Vol
	//        (["目标剧 S01 TMDB:12345", "目标剧 Part 2 S01 TMDB:99999"]):
	//        - querying tv 12345 ("目标剧") rejects BOTH "目标剧 S01 Part 3 4K" and "目标剧 S01 Part 2 4K";
	//        - querying tv 99999 ("目标剧 Part 2") matches "目标剧 S01 Part 2 4K" and rejects "目标剧 S01 Part 3 4K"!
	sameBasePartMsg := Message{
		Text: "1. 📺 目标剧 S01 TMDB:12345\n2. 📺 目标剧 Part 2 S01 TMDB:99999\n",
		Buttons: []Button{
			{Text: "目标剧 S01 Part 3 4K", URL: "https://115cdn.com/s/r8_samebase_part3"},
			{Text: "目标剧 S01 Part 2 4K", URL: "https://115cdn.com/s/r8_samebase_part2"},
		},
	}
	if leak12345 := Parse(sameBasePartMsg, resources.Query{Title: "目标剧", MediaType: "tv", TMDBID: 12345}, true, true); len(leak12345) != 0 {
		t.Fatalf("same-base Part blocks leaked Part 2/3 button into base tv 12345 ('目标剧'): %+v", leak12345)
	}
	hit99999 := Parse(sameBasePartMsg, resources.Query{Title: "目标剧 Part 2", MediaType: "tv", TMDBID: 99999}, true, true)
	if len(hit99999) != 1 || hit99999[0].URL != "https://115cdn.com/s/r8_samebase_part2" {
		t.Fatalf("expected only '目标剧 S01 Part 2 4K' to match tv 99999 ('目标剧 Part 2'), got %+v", hit99999)
	}
}

func TestRound9TightStandaloneNegationDecoupledDesensitizationAndFixedPointDecorations(t *testing.T) {
	// 1. P1: Titles ending in "无" ("片名：虚无 提取码 ab12", "片名：虚无提取码 ab12", "片名：某片 无 提取码 ab12")
	//    paired with a single generic 115 button MUST extract Password == "ab12" AND strip "ab12" completely
	//    from Title and RawText!
	for _, tc := range []struct {
		text      string
		wantTitle string
	}{
		{text: "片名：虚无 提取码 ab12", wantTitle: "虚无"},
		{text: "片名：虚无提取码 ab12", wantTitle: "虚无"},
		{text: "片名：某片 无 提取码 ab12", wantTitle: "某片 无"},
	} {
		m := Message{
			Text:    tc.text,
			Buttons: []Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/r9_xuwu_115"}},
		}
		rows := Parse(m, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
		if len(rows) != 1 || rows[0].Password != "ab12" || rows[0].Title != tc.wantTitle {
			t.Fatalf("text %q unexpected parse result (want Title=%q Password='ab12'): %+v", tc.text, tc.wantTitle, rows)
		}
		for _, secret := range []string{"ab12", "提取码"} {
			if strings.Contains(rows[0].Title, secret) || strings.Contains(rows[0].RawText, secret) {
				t.Fatalf("text %q leaked %q into Title=%q RawText=%q", tc.text, secret, rows[0].Title, rows[0].RawText)
			}
		}
	}

	// 2. P1 anti-regression:
	//    - "片名：影片 无需密码 https://example.test/x?key=ab12" -> Password == "", zero URL/domain/ab12 in Title & RawText;
	//    - "片名：影片 无需密码 1080P" -> extractPasscode == "" and Parse Password == "".
	noPassURLMsg := Message{
		Text:    "片名：影片 无需密码 https://example.test/x?key=ab12",
		Buttons: []Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/r9_nopass_url"}},
	}
	noPassURLRows := Parse(noPassURLMsg, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
	if len(noPassURLRows) != 1 || noPassURLRows[0].Password != "" {
		t.Fatalf("expected Password=='' for negated-passcode URL card, got %+v", noPassURLRows)
	}
	for _, forbidden := range []string{"example.test", "://", "ab12", "https"} {
		if strings.Contains(strings.ToLower(noPassURLRows[0].Title), forbidden) || strings.Contains(strings.ToLower(noPassURLRows[0].RawText), forbidden) {
			t.Fatalf("negated-passcode URL card leaked %q into Title=%q RawText=%q", forbidden, noPassURLRows[0].Title, noPassURLRows[0].RawText)
		}
	}

	if gotCode := extractPasscode("片名：影片 无需密码 1080P"); gotCode != "" {
		t.Fatalf("extractPasscode('片名：影片 无需密码 1080P') = %q, want empty", gotCode)
	}
	noPassSpecMsg := Message{
		Text:    "片名：影片 无需密码 1080P",
		Buttons: []Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/r9_nopass_1080p"}},
	}
	noPassSpecRows := Parse(noPassSpecMsg, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
	if len(noPassSpecRows) != 1 || noPassSpecRows[0].Password != "" {
		t.Fatalf("expected Password=='' for '片名：影片 无需密码 1080P', got %+v", noPassSpecRows)
	}

	// 3. P2: Fixed-point stripping of leading numbering, emojis/symbols, media-type brackets, and title field prefixes
	//    ("剧名：", "片名：", etc.) before building canonical/conflict keys!
	for _, secondLine := range []string{
		"2. 📺 剧名：目标剧 Part 2 S01 TMDB:99999",
		"📺 2. 片名：目标剧 Part 2 S01 TMDB:99999",
		"📺 2. 【剧集】片名：目标剧 Part 2 S01 TMDB:99999",
		"2️⃣ 【剧集】剧名：目标剧 Part 2 S01 TMDB:99999",
	} {
		msg := Message{
			Text: "1. 📺 剧名：目标剧 S01 TMDB:12345\n" + secondLine + "\n",
			Buttons: []Button{
				{Text: "目标剧 S01 Part 2 4K", URL: "https://115cdn.com/s/r9_part2"},
				{Text: "目标剧 S01 Part 3 4K", URL: "https://115cdn.com/s/r9_part3"},
			},
		}
		if leak := Parse(msg, resources.Query{Title: "目标剧", MediaType: "tv", TMDBID: 12345}, true, true); len(leak) != 0 {
			t.Fatalf("decorated block %q failed to block Part 2 / Part 3 fallback onto tv 12345: %+v", secondLine, leak)
		}
		hitP2 := Parse(msg, resources.Query{Title: "目标剧 Part 2", MediaType: "tv", TMDBID: 99999}, true, true)
		if len(hitP2) != 1 || hitP2[0].URL != "https://115cdn.com/s/r9_part2" {
			t.Fatalf("decorated block %q failed to match '目标剧 Part 2' on tv 99999: %+v", secondLine, hitP2)
		}
	}

	// Contrast: when the second decorated block has a different base title ("2. 📺 剧名：其他剧 Part 2 S01 TMDB:99999"),
	// querying tv 12345 ("目标剧") MUST still hit "目标剧 S01 Part 2 4K"!
	contrastDecorMsg := Message{
		Text: "1. 📺 剧名：目标剧 S01 TMDB:12345\n2. 📺 剧名：其他剧 Part 2 S01 TMDB:99999\n",
		Buttons: []Button{
			{Text: "目标剧 S01 Part 2 4K", URL: "https://115cdn.com/s/r9_contrast_hit"},
			{Text: "其他剧 S01 Part 2 4K", URL: "https://115cdn.com/s/r9_contrast_drop"},
		},
	}
	gotContrast := Parse(contrastDecorMsg, resources.Query{Title: "目标剧", MediaType: "tv", TMDBID: 12345}, true, true)
	if len(gotContrast) != 1 || gotContrast[0].URL != "https://115cdn.com/s/r9_contrast_hit" {
		t.Fatalf("contrast decorated multi-TV message failed to match '目标剧 S01 Part 2 4K' for tv 12345: %+v", gotContrast)
	}
}

func TestRound10NegatedPasscodeSpecPreservationAndDottedNumberedTitles(t *testing.T) {
	// 1. P2-①: "片名：影片 无需密码 1080P" + single generic 115 button:
	//    Password == "" AND both Title and RawText retain "1080P" (and Quality == "1080P")!
	for _, tc := range []struct {
		text     string
		wantSpec string
	}{
		{text: "片名：影片 无需密码 1080P", wantSpec: "1080P"},
		{text: "片名：影片 免提取码 HDR10+", wantSpec: "HDR10+"},
		{text: "片名：影片 无密码 60帧", wantSpec: "60帧"},
	} {
		m := Message{
			Text:    tc.text,
			Buttons: []Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/r10_nopass_spec"}},
		}
		rows := Parse(m, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
		if len(rows) != 1 || rows[0].Password != "" {
			t.Fatalf("text %q expected 1 row with empty Password, got %+v", tc.text, rows)
		}
		if !strings.Contains(rows[0].Title, tc.wantSpec) || !strings.Contains(rows[0].RawText, tc.wantSpec) {
			t.Fatalf("text %q lost spec %q: Title=%q RawText=%q", tc.text, tc.wantSpec, rows[0].Title, rows[0].RawText)
		}
	}

	// Non-whitelisted random token ("无需密码 ab12"), explicit delimiter/bracket ("无需密码：1080P", "无需密码=[1080P]"),
	// and non-negated title ending in 无 ("片名：虚无 提取码 ab12") MUST still strip the token from Title & RawText!
	for _, tc := range []struct {
		text          string
		forbidden     string
		wantPassAfter string
	}{
		{text: "片名：影片 无需密码 ab12", forbidden: "ab12", wantPassAfter: ""},
		{text: "片名：影片 无需密码：ab12", forbidden: "ab12", wantPassAfter: ""},
		{text: "片名：影片 无需密码=[ab12]", forbidden: "ab12", wantPassAfter: ""},
		{text: "片名：影片 无需密码：1080P", forbidden: "1080P", wantPassAfter: ""},
		{text: "片名：影片 无需密码=[1080P]", forbidden: "1080P", wantPassAfter: ""},
		{text: "片名：虚无 提取码 ab12", forbidden: "ab12", wantPassAfter: "ab12"},
	} {
		m := Message{
			Text:    tc.text,
			Buttons: []Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/r10_strip_guard"}},
		}
		rows := Parse(m, resources.Query{MediaType: "movie", TMDBID: 27205}, true, true)
		if len(rows) != 1 || rows[0].Password != tc.wantPassAfter {
			t.Fatalf("text %q expected Password=%q, got %+v", tc.text, tc.wantPassAfter, rows)
		}
		if strings.Contains(rows[0].Title, tc.forbidden) || strings.Contains(rows[0].RawText, tc.forbidden) {
			t.Fatalf("text %q leaked %q into Title=%q RawText=%q", tc.text, tc.forbidden, rows[0].Title, rows[0].RawText)
		}
	}

	// 2. P2-②: Dotted numeric titles ("12.Monkeys.S01.1080P") in multi-TV messages!
	//    Both ["12 Monkeys S01 TMDB:12345", "其他剧 S01 TMDB:99999"] and
	//    ["1. 12 Monkeys S01 TMDB:12345", "2. 其他剧 S01 TMDB:99999"] MUST match ID-less button "12.Monkeys.S01.1080P"!
	for _, body := range []string{
		"12 Monkeys S01 TMDB:12345\n其他剧 S01 TMDB:99999\n",
		"1. 12 Monkeys S01 TMDB:12345\n2. 其他剧 S01 TMDB:99999\n",
		"1️⃣ 📺 剧名：12 Monkeys S01 TMDB:12345\n2️⃣ 📺 剧名：其他剧 S01 TMDB:99999\n",
	} {
		m := Message{
			Text: body,
			Buttons: []Button{
				{Text: "12.Monkeys.S01.1080P", URL: "https://115cdn.com/s/r10_12monkeys_hit"},
				{Text: "其他剧 S01 1080P", URL: "https://115cdn.com/s/r10_other_drop"},
			},
		}
		got := Parse(m, resources.Query{Title: "12 Monkeys", MediaType: "tv", TMDBID: 12345}, true, true)
		if len(got) != 1 || got[0].URL != "https://115cdn.com/s/r10_12monkeys_hit" {
			t.Fatalf("body %q failed to match button '12.Monkeys.S01.1080P' for Title='12 Monkeys': %+v", body, got)
		}
	}

	// Anti-regression: decorated split-Part multi-TV blocks MUST still reject Part 2 / Part 3 fallback onto tv 12345!
	antiRegSplitMsg := Message{
		Text: "1. 📺 剧名：目标剧 S01 TMDB:12345\n2. 📺 剧名：目标剧 Part 2 S01 TMDB:99999\n",
		Buttons: []Button{
			{Text: "目标剧 S01 Part 2 4K", URL: "https://115cdn.com/s/r10_antireg_p2"},
			{Text: "目标剧 S01 Part 3 4K", URL: "https://115cdn.com/s/r10_antireg_p3"},
		},
	}
	if leak := Parse(antiRegSplitMsg, resources.Query{Title: "目标剧", MediaType: "tv", TMDBID: 12345}, true, true); len(leak) != 0 {
		t.Fatalf("decorated split-Part blocks leaked Part 2/3 button onto tv 12345: %+v", leak)
	}
}
