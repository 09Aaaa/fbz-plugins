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
