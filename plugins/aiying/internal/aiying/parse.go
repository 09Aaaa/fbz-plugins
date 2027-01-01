package aiying

import (
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"dev.09a.aiying/internal/resources"
)

type Entity struct {
	Label, URL string
	Offset     int
}
type Button struct{ Text, Data, URL string }
type Message struct {
	ID       int32
	Text     string
	Entities []Entity
	Buttons  []Button
}

type Candidate struct {
	Title    string
	URL      string
	Password string
	Kind     string
	Quality  string
	Size     string
	Scope    string
	Season   int
	Episodes []int
	Through  int
	RawText  string
}

var (
	urlStartPattern          = regexp.MustCompile(`(?i)https?://|ed2k://|magnet:\?|tg://|(?:www\.)?(?:115\.com|115cdn\.com|anxia\.com)/s/[a-z0-9_-]`)
	nextURLSchemeHead        = regexp.MustCompile(`(?i)^(?:https?://|ed2k://|magnet:\?|tg://)`)
	magnetHTTPParamPrefixRe  = regexp.MustCompile(`(?i)[?&](?:tr(?:\.[0-9]+)?|as|xs|ws)=$`)
	shareHostSlashSPattern   = regexp.MustCompile(`(?i)^(?:https?://)?(?:www\.)?(?:115\.com|115cdn\.com|anxia\.com)/s/`)
	sharePrefixPattern       = regexp.MustCompile(`(?i)^(?:https?://)?(?:www\.)?(?:115\.com|115cdn\.com|anxia\.com)/s/[a-z0-9_-]+/?`)
	shareResourcePattern     = regexp.MustCompile(`(?i)^(?:https?://)?(?:www\.)?(?:115\.com|115cdn\.com|anxia\.com)/s/[a-z0-9_-]+(?:[/?#].*)?$`)
	ed2kSpanScanPattern      = regexp.MustCompile(`^[Ee][Dd]2[Kk]://\|[Ff][Ii][Ll][Ee]\|[^|\r\n]+\|[0-9]+\|[0-9A-Fa-f]{32}\|(?:[^|/\s\r\n][^|\s\r\n]*\|)*(?:/\|(?:[^|/\s\r\n][^|\s\r\n]*\|)*)?/`)
	passcodeOpenWrapChars    = `\[\(\{【「『（《"'“”‘’\x60`
	passcodeCloseWrapChars   = `\]\)\}】」』）》"'“”‘’\x60`
	outOfURLPathCNPassHead   = regexp.MustCompile(`^(?:[` + passcodeOpenWrapChars + `]\s*)*(?:提取码|访问码|密码)(?:\s*[:：=]|\s+|[` + passcodeOpenWrapChars + `])`)
	outOfURLCommaPassHead    = regexp.MustCompile(`(?i)^,\s*(?:[` + passcodeOpenWrapChars + `]\s*)*(?:pwd|password|receive_code|提取码|访问码|密码)(?:\s*[:：=]|\s+|[` + passcodeOpenWrapChars + `])`)
	outOfURLCommaNextURLHead = regexp.MustCompile(`(?i)^,\s*(?:https?://|ed2k://|magnet:\?|tg://|(?:www\.)?(?:115\.com|115cdn\.com|anxia\.com)/s/[a-z0-9_-])`)
	inQueryCNPassHead        = regexp.MustCompile(`^(?:[` + passcodeOpenWrapChars + `]\s*)*(?:提取码|访问码|密码)(?:\s*[:：]|\s+|[` + passcodeOpenWrapChars + `]|=(?:\s|[` + passcodeOpenWrapChars + `]))`)
	inQueryCommaPassHead     = regexp.MustCompile(`(?i)^,\s*(?:[` + passcodeOpenWrapChars + `]\s*)*(?:pwd|password|receive_code|提取码|访问码|密码)(?:\s*[:：]|\s+|[` + passcodeOpenWrapChars + `]|\s*=(?:\s|[` + passcodeOpenWrapChars + `]))`)
	passcode                 = regexp.MustCompile(`(?i)(?:(?:提取码|访问码|密码)\s*[:：=]?\s*(?:[` + passcodeOpenWrapChars + `]\s*)*|(?:password|pwd|receive_code)\s*[:：=]\s*(?:[` + passcodeOpenWrapChars + `]\s*)*|(?:^|[^a-z0-9])(?:password|pwd|receive_code)(?:\s+(?:[` + passcodeOpenWrapChars + `]\s*)*|(?:[` + passcodeOpenWrapChars + `]\s*)+))([a-z0-9_-]+)`)
	knownURLSchemePrefixRe   = regexp.MustCompile(`(?i)(?:https?://|ed2k://|magnet:\?|tg://|ftp://|(?:www\.)?(?:115\.com|115cdn\.com|anxia\.com)/s/[a-z0-9_-])`)
	passcodeEmptyStrip       = regexp.MustCompile(`(?i)[\s,，;；|/?&=-]*(?:提取码|访问码|密码|(?:^|[^a-z0-9])(?:password|pwd|receive_code))\s*(?:[:：=](?:\s*[` + passcodeOpenWrapChars + `]+\s*[` + passcodeCloseWrapChars + `]+)?|(?:\s*[` + passcodeOpenWrapChars + `]+\s*[` + passcodeCloseWrapChars + `]+))`)
	bracketedYearToken       = regexp.MustCompile(`\(\s*(?:19|20)[0-9]{2}\s*\)|（\s*(?:19|20)[0-9]{2}\s*）|\[\s*(?:19|20)[0-9]{2}\s*\]|【\s*(?:19|20)[0-9]{2}\s*】`)
	tmdbLabel               = regexp.MustCompile(`(?i)(?:tmdb(?:[\s_-]*id)?[\s_:：#=-]+|tmdb[\s_:：#=-]*|themoviedb\.org/(?:tv|movie)/)([0-9]+)`)
	tmdbMovieURL            = regexp.MustCompile(`(?i)themoviedb\.org/movie/[0-9]+`)
	tmdbTVURL               = regexp.MustCompile(`(?i)themoviedb\.org/tv/[0-9]+`)
	seasonLabel             = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])S([0-9]{1,2})(?:\b|E|[^a-z0-9])|第\s*([0-9]{1,2}|[一二两三四五六七八九十]+)\s*季`)
	episodeTail             = regexp.MustCompile(`(?i)^E(?:P)?[0-9]|^[0-9]`)
	episodeLabel            = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:S[0-9]{1,2}[ ._-]*)?E(?:P)?([0-9]{1,3})(?:\s*[-~–—]\s*E?(?:P)?([0-9]{1,3}))?|第\s*([0-9]{1,3})(?:\s*[-~–—]\s*([0-9]{1,3}))?\s*集`)
	packTotalLabel          = regexp.MustCompile(`全\s*([0-9]+)\s*集`)
	packLabel               = regexp.MustCompile(`(?i)全\s*[0-9]+\s*集|complete\s+season|complete|全集|全季|整季|完结`)
	ongoingLabel            = regexp.MustCompile(`更(?:新)?至\s*(?:第\s*)?([0-9]+)\s*集|热更`)
	tvSeriesFeature         = regexp.MustCompile(`(?i)全\s*[0-9]+\s*集|更(?:新)?至\s*(?:第\s*)?[0-9]+\s*集|complete\s+season|全集|全季|整季|热更`)
	qualityLabel            = regexp.MustCompile(`(?i)2160p|1080p|720p|8K|4K|remux`)
	sizeLabel               = regexp.MustCompile(`(?i)[0-9]+(?:\.[0-9]+)?\s*(?:[TGM](?:i?B)?)\b`)
	unsafeSearch            = regexp.MustCompile(`(?i)://|(?:115\.com|115cdn\.com|anxia\.com)\s*/|^[/!@]`)
	movieBracketLabel       = regexp.MustCompile(`(?i)[\[【]\s*(?:[^\s\]】]{0,12}电影|movie|film)\s*[\]】]`)
	tvBracketLabel          = regexp.MustCompile(`(?i)[\[【]\s*(?:电视剧|剧集|连续剧|短剧|国产剧|美剧|韩剧|日剧|动漫|番剧|综艺|tv)\s*[\]】]`)
	movieFieldLabel         = regexp.MustCompile(`(?i)(?:^|[\s|｜/;,，。、\[【(（])(?:媒体类型|资源类型|类型|分类|type|category)\s*[:：=]\s*[^\r\n;；|｜:：=]{0,20}?(?:电影|\bmovie\b|\bfilm\b)`)
	tvFieldLabel            = regexp.MustCompile(`(?i)(?:^|[\s|｜/;,，。、\[【(（])(?:媒体类型|资源类型|类型|分类|type|category)\s*[:：=]\s*[^\r\n;；|｜:：=]{0,20}?(?:电视剧|剧集|连续剧|短剧|国产剧|美剧|韩剧|日剧|动漫|番剧|综艺|\btv\b|\bseries\b)`)
	movieLabel              = regexp.MustCompile(movieBracketLabel.String() + "|" + movieFieldLabel.String())
	tvLabel                 = regexp.MustCompile(tvBracketLabel.String() + "|" + tvFieldLabel.String())
	gapPrefixedSize         = regexp.MustCompile(`(?i)(?:文件大小|资源大小|总大小|大小|体积|容量|尺寸|\bsize)\s*[:：=]\s*[0-9]+(?:\.[0-9]+)?\s*(?:TiB|GiB|MiB|KiB|TB|GB|MB|KB|T|G|M|K)`)
	leadingGapSizeCore      = `(?:(?:文件大小|资源大小|总大小|大小|体积|容量|尺寸|\bsize)\s*[:：=]\s*)?[0-9]+(?:\.[0-9]+)?\s*(?:TiB|GiB|MiB|KiB|TB|GB|MB|KB|T|G|M)\b`
	leadingGapSizeToken     = regexp.MustCompile(`(?i)^[\s,，;；|/-]*(?:\(\s*` + leadingGapSizeCore + `\s*\)|（\s*` + leadingGapSizeCore + `\s*）|\[\s*` + leadingGapSizeCore + `\s*\]|【\s*` + leadingGapSizeCore + `\s*】|` + leadingGapSizeCore + `)`)
	gapMetadataCN           = regexp.MustCompile(`中英双语字幕|简繁双语字幕|导演剪辑版|周年纪念版|国粤英多语|次世代音轨|杜比全景声|未删减版|无删减版|蓝光原盘|杜比视界|杜比音效|菁彩视界|菁彩HDR|臻彩视界|高帧率版|高码率版|无水印版|无损音轨|国粤双语|中英双语|国英双语|简繁双语|国语配音|粤语配音|英语配音|日语配音|韩语配音|台配国语|中英双字|中英字幕|简繁中字|简繁字幕|特效字幕|内封字幕|内嵌字幕|外挂字幕|中文字幕|双语字幕|官方字幕|加长版|修复版|重制版|收藏版|珍藏版|典藏版|公映版|剧场版|完整版|特别版|终极版|纪念版|高帧率|高帧版|高码率|高码版|臻彩版|原盘版|蓝光版|纯净版|官中版|中字版|双语版|国语版|粤语版|特效版|内封版|外挂版|全集版|译制版|合集版|未删减|无删减|无水印|无台标|无广告|全景声|次世代|多音轨|双音轨|超高清|连载中|未完结|更新中|官中|高帧|高码|菁彩|臻彩|蓝光|原盘|超清|高清|无损|音轨|国粤|粤国|国配|粤配|台配|中英|双语|多语|国语|粤语|英语|日语|韩语|原声|配音|简繁|繁简|简体|繁体|特效|中字|双字|内封|内嵌|外挂|无字|官译|字幕|完结|全集|全季|整季|连载|合集`)
	specEditionSuffixCN     = regexp.MustCompile(`(?:重制|修复|典藏|收藏|珍藏|纯净|未删减|无删减|导演剪辑|加长|蓝光|原盘|高码|高帧|官中|中字|双语|国语|粤语|特效|内封|外挂|完整|全集|60帧|120帧)版`)
	orphanEditionTokenCN    = regexp.MustCompile(`(?:^|\s)版(?:$|\s)`)
	specFrameBitToken       = regexp.MustCompile(`(?i)(?:(?:4320p|2160p|1440p|1080p|1080i|720p|576p|480p|[248]K)[\s._/-]*)?[0-9]{1,3}(?:\.[0-9]+)?\s*(?:fps|帧率|帧|hz|赫兹|bit|bits|位色深|位)(?:版)?`)
	gapMetadataASCII        = regexp.MustCompile(`(?i)[0-9]+(?:\.[0-9]+)?\s*(?:TiB|GiB|MiB|KiB|TB|GB|MB|KB|T|G|M|K)|[0-9]{3,4}x[0-9]{3,4}|(?:(?:UHD[\s._-]*)?BD[\s._-]*)?(?:4320p|2160p|1440p|1080p|1080i|720p|576p|480p|[248]K)|[0-9]{1,3}(?:\.[0-9]+)?\s*(?:fps|hz)|(?:12|10|8)[ -]?bits?|Dolby[\s._-]*Vision|Dolby[\s._-]*Atmos|DTS[-._\s]*HD[-._\s]*Master(?:\s*Audio)?|DTS[-._\s]*HD[-._\s]*MA|DTS[-._\s]*HD[-._\s]*HRA|DTS[-._\s]*HD|DTS[-:._\s]*X|DTS|DVDRip|DVDScr|DVD[59]|DVD|DoVi|DV|HDR10Plus|HDR10\+|HDR10|HDR|WEB-?DL|WEBRip|WEB|Blu-?Ray|BDRip|BDMV|BD|DD\+[ ._-]*[0-9]\.[0-9]|DD\+|DDP[ ._-]*[0-9]\.[0-9]|DDP|DD[ ._-]*[0-9]\.[0-9]|DD|AAC[ ._-]*[0-9]\.[0-9]|AAC|E-?AC-?3|AC-?3|H\.?26[45]|x26[45]|MPEG-?[24]|VC-?1|TrueHD|REMUX|Atmos|HEVC|HDTV|IMAX|ALAC|FLAC|LPCM|Opus|EDR|HLG|SDR|UHD|ISO|AVC|AV1|VP9|PCM|MP3|HQ|[257]\.[01]\.[24]|[257]\.[01]`)
	ed2kSubItemCN           = regexp.MustCompile(`第\s*(?:[0-9]{1,3}|[零一二两三四五六七八九十百]+)\s*[-~–—]\s*(?:[0-9]{1,3}|[零一二两三四五六七八九十百]+)\s*[季集话期]|第\s*(?:[0-9]{1,3}|[零一二两三四五六七八九十百]+)\s*[季集话期]|更(?:新)?至\s*(?:第\s*)?[0-9]+\s*[集话期]|全\s*[0-9]+\s*[集话期]|全集|全季|整季|完结|连载`)
	ed2kSubItemASCII        = regexp.MustCompile(`(?i)S[0-9]{1,2}[ ._-]*EP[0-9]{1,3}v[0-9]+|S[0-9]{1,2}[ ._-]*E[0-9]{1,3}v[0-9]+|S[0-9]{1,2}[ ._-]*EP[0-9]{1,3}|S[0-9]{1,2}[ ._-]*E[0-9]{1,3}|[0-9]{1,2}x[0-9]{1,3}v[0-9]+|[0-9]{1,2}x[0-9]{1,3}|Season\s*[0-9]{1,2}|S[0-9]{1,2}|Episode\s*[._-]?\s*[0-9]{1,3}(?:v[0-9]+)?|EP[0-9]{1,3}v[0-9]+|E[0-9]{1,3}v[0-9]+|EP[0-9]{1,3}|E[0-9]{1,3}|(?:Volume|Vol|Part|Disc|Disk|CD)\s*[._-]?\s*[0-9]{1,3}(?:v[0-9]+)?`)
	buttonTVScopeASCII      = regexp.MustCompile(`(?i)S[0-9]{1,2}[ ._-]*EP[0-9]{1,3}v[0-9]+|S[0-9]{1,2}[ ._-]*E[0-9]{1,3}v[0-9]+|S[0-9]{1,2}[ ._-]*EP[0-9]{1,3}|S[0-9]{1,2}[ ._-]*E[0-9]{1,3}|[0-9]{1,2}x[0-9]{1,3}v[0-9]+|[0-9]{1,2}x[0-9]{1,3}|Season\s*[0-9]{1,2}|S[0-9]{1,2}|Episode\s*[._-]?\s*[0-9]{1,3}(?:v[0-9]+)?|EP[0-9]{1,3}v[0-9]+|E[0-9]{1,3}v[0-9]+|EP[0-9]{1,3}|E[0-9]{1,3}`)
	buttonDiscScopeCN       = regexp.MustCompile(`第\s*(?:[0-9]{1,3}|[零一二两三四五六七八九十百]+)\s*(?:[-~–—]\s*(?:[0-9]{1,3}|[零一二两三四五六七八九十百]+)\s*)?[碟盘]|全\s*[0-9]+\s*[碟盘]`)
	buttonDiscScopeASCII    = regexp.MustCompile(`(?i)(?:Disc|Disk|CD)\s*[._#-]?\s*(?:[0-9]{1,3}(?:v[0-9]+)?|[IVX]{1,4})`)
	buttonTVPartVolASCII    = regexp.MustCompile(`(?i)(?:Volume|Vol\.?|Part|Pt\.?)\s*[._#-]?\s*(?:[0-9]{1,3}(?:v[0-9]+)?|One|Two|Three|Four|[IVX]{1,4})`)
	ed2kIndexTokenASCII     = regexp.MustCompile(`(?i)[0-9]{1,3}v[0-9]+|[0-9]{1,3}`)
	emptyBracketsStrip      = regexp.MustCompile(`\(\s*\)|（\s*）|\[\s*\]|【\s*】|\{\s*\}|「\s*」|『\s*』|《\s*》|"\s*"|'\s*'|“\s*”|‘\s*’`)
	openBracketSpaceStrip   = regexp.MustCompile(`([(\[{（【「『《])\s+`)
	closeBracketSpaceStrip  = regexp.MustCompile(`\s+([)\]}）】」』》])`)
	genericAnchorExact      = regexp.MustCompile(`(?i)^(?:(?:115|阿里云?|夸克|百度|迅雷|天翼|移动|联通|UC)?\s*(?:网盘|云盘|资源|分享|下载|播放|观看)?\s*(?:链接|地址|资源|分享|下载|直链)|(?:备用|主线|高速|极速|专线)+\s*(?:高速|极速|备用)?\s*(?:链接|地址|直链|线路|节点|入口|通道|盘)[0-9一二三四五六七八九十]*|(?:115|ed2k|magnet|磁力|电驴)\s*(?:网盘|云盘|链接|地址|资源|分享|下载)?|(?:线路|节点|入口|通道)\s*[0-9一二三四五六七八九十]*|(?:备用盘|主盘)|(?:点击|点此|立即|马上|一键)?\s*(?:获取|查看|打开|下载|转存|保存|进入|前往|直达)(?:\s*(?:链接|地址|资源|网盘))?|(?:share|download|open|get|view|pan|cloud|resource|magnet|ed2k|115)?\s*link|click\s*here|download|open|view)$`)
	genericButtonNoise      = regexp.MustCompile(`(?i)115\s*(?:网盘|云盘|链接|地址|资源|分享|下载)?|(?:阿里云?|夸克|百度|迅雷|天翼|移动|联通|UC)\s*(?:网盘|云盘)?|(?:ed2k|magnet|磁力|电驴)\s*(?:链接|地址|资源|下载)?|(?:网盘|云盘|资源|分享|下载|播放|观看)\s*(?:链接|地址|资源|分享|下载|直链|线路|入口|通道)|(?:备用|主线|高速|极速|专线)+\s*(?:高速|极速|备用)?\s*(?:链接|地址|直链|线路|节点|入口|通道|盘|源)[0-9一二三四五六七八九十]*|(?:点击|点此|立即|马上|一键)\s*(?:获取|查看|打开|下载|转存|保存|进入|前往|直达)|(?:线路|节点|地址|链接|入口|通道)\s*[0-9一二三四五六七八九十]+|(?:备用盘|主盘)|\b(?:share|download|open|get|view|pan|cloud|resource|magnet|ed2k|link)\b`)
	paginationSnippet         = regexp.MustCompile(`(?i)第\s*[0-9]+\s*(?:/\s*[0-9]+\s*)?页|共\s*[0-9]+\s*(?:页|条|个(?:结果|资源)?)|page\s*[0-9]+(?:\s*/\s*[0-9]+)?`)
	remainingSnippet          = regexp.MustCompile(`(?:本月|今日|今天|当日)剩余(?:搜索)?(?:次数|额度|配额)\s*[：:]\s*[0-9]+(?:\s*次)?`)
	cardTitleKeyPrefix        = regexp.MustCompile(`(?i)^(?:电影名|影视名|资源名|作品名|番剧名|剧集名|片名|剧名|影名|影片|番名|名称|标题|作品|title|name)\s*[:：=]\s*`)
	leadingBracketMediaPrefix = regexp.MustCompile(`(?i)^[\[【(（]\s*(?:[^\s\]】)）]{0,12}电影|电视剧|剧集|连续剧|短剧|国产剧|美剧|韩剧|日剧|港剧|台剧|泰剧|英剧|动漫|动画|番剧|综艺|纪录片|movie|film|tv|series|anime)\s*[\]】)）]`)
	leadingTitleNumberPrefix  = regexp.MustCompile(`^(?:[0-9#*]\x{fe0f}?\x{20e3}|\x{1f51f}|[0-9]{1,3}[.、．)）]|[\[【(（]\s*[0-9]{1,2}\s*[\]】)）]|#\s*[0-9]{1,2}|[\x{2460}-\x{249b}\x{24ea}-\x{24ff}\x{2776}-\x{2793}\x{3220}-\x{3229}\x{3251}-\x{325f}\x{3280}-\x{3289}\x{32b1}-\x{32bf}])`)
	cardSpecKeyPrefix         = regexp.MustCompile(`(?i)^(?:视频规格|资源规格|资源标签|规格|画质|分辨率|清晰度|标签|tags?|质量|格式|编码|视频编码|音频编码|音轨|音频|声道|字幕|语言|配音|状态|更新状态|更新|集数|季数|季集|更至|版本)\s*[:：=]\s*`)
	cardSizeKeyPrefix      = regexp.MustCompile(`(?i)^(?:文件大小|资源大小|总大小|大小|体积|容量|尺寸|size)\s*[:：=]\s*`)
	cardMetaKeyPrefix      = regexp.MustCompile(`(?i)^(?:上映日期|上映时间|首播|年份|年代|上映|豆瓣评分|imdb评分|评分|豆瓣|imdb|tmdb(?:[\s_-]*id)?|媒体类型|资源类型|类型|分类|制片国家(?:/地区)?|国家(?:/地区)?|地区|国家|时长|片长|单集片长|外文名|原名|别名|又名|译名|导演|编剧|主演|演员|制片|剧情简介|内容简介|影片简介|故事简介|简介|剧情|故事|梗概|synopsis|plot|overview|summary|链接|网盘|地址|资源|官方频道|频道|群组|讨论组|官网|网站|网址|主页|channel|group|website|分享者|上传者|来源|出处|备注|说明|注意|提示|note|remark|发布时间|发布日期|更新时间|发布|日期|时间)\s*[:：=]\s*`)
	cardSkipRawPrefix      = regexp.MustCompile(`(?i)^(?:剧情简介|内容简介|影片简介|故事简介|简介|剧情|故事|梗概|synopsis|plot|overview|summary|官方频道|频道|群组|讨论组|官网|网站|网址|主页|channel|group|website|分享者|上传者|来源|出处)\s*[:：=]`)
	keyOnlyLinePattern     = regexp.MustCompile(`^[^\s:：=]{1,16}\s*[:：=]\s*$`)
	cardRemarkPrefix       = regexp.MustCompile(`(?i)^(?:备注|说明|注意|提示|note|remark)\s*[:：=]\s*`)
	inlineSynopsisTail     = regexp.MustCompile(`(?i)(?:^|[\s|｜/;；,，])(?:剧情简介|内容简介|影片简介|故事简介|简介|剧情|故事|梗概|synopsis|plot|overview|summary)\s*[:：=][^\r\n]*`)
	negTechTokenCore       = `(?:杜比全景声|杜比视界|杜比音效|全景声|蓝光原盘|原盘|国粤双语|中英双语|双语字幕|特效字幕|中文字幕|国语中字|内封字幕|简繁中字|简繁字幕|国粤|粤国|特效|内封|封字|中英|双语|简繁|繁简|中字|简体|繁体|字幕|4320p|2160p|1080p|720p|8k|4k|dolby[\s._-]*vision|dolby[\s._-]*atmos|hdr10plus|hdr10\+|hdr10|hdr|hlg|dovi|dv|remux|blu[\s._-]*ray[\s._-]*disc|blu[\s._-]*ray|uhd[\s._-]*bd|bdrip|bdmv|iso|web[\s._-]*dl|web[\s._-]*rip|true[\s._-]*hd|dts[\s._-]*hd|ddp(?:5\.1|7\.1)|ddp|eac3|dd\+|atmos)`
	negTechTokenStartRe    = regexp.MustCompile(`(?i)^` + negTechTokenCore)
	negTriggerCNRe         = regexp.MustCompile(`^(?:不支持|不含|未含|没有|不是|并非|无|非)`)
	negTriggerENRe         = regexp.MustCompile(`(?i)^(?:no\s+|non-\s*|without\s+|not\s+|non)`)
	negQualifierSkipRe     = regexp.MustCompile(`^[ \t:：_-]*(?:(?:任何|真|原生|原版)[ \t]*)?`)
	posTurnCNRe            = regexp.MustCompile(`^(?:但是|但|不过|而是|改为|支持|包含|含有|含|带有|附带|带|仅有|只有|唯有|有|提供|保留)`)
	posTurnENRe            = regexp.MustCompile(`(?i)^(?:but|however|instead|with|has|have|supports?|includes?|only)\b`)
)

func init() {
	gapMetadataCN.Longest()
	specEditionSuffixCN.Longest()
	specFrameBitToken.Longest()
	gapMetadataASCII.Longest()
	ed2kSubItemCN.Longest()
	ed2kSubItemASCII.Longest()
	buttonTVScopeASCII.Longest()
	buttonDiscScopeCN.Longest()
	buttonDiscScopeASCII.Longest()
	buttonTVPartVolASCII.Longest()
	ed2kIndexTokenASCII.Longest()
	negTechTokenStartRe.Longest()
}

func isZeroWidthRune(r rune) bool {
	switch r {
	case '\u200b', '\u200c', '\u200d', '\u2060', '\ufeff', '\u180e':
		return true
	default:
		return false
	}
}

// NormalizeHorizontalSpace converts all non-linebreak Unicode whitespace
// (unicode.IsSpace(r) && r != '\n' && r != '\r', including \u3000, \u00a0, \t)
// to ordinary ASCII space ' ' and strips zero-width characters (\u200b, \u200c,
// \u200d, \u2060, \ufeff, \u180e).
func NormalizeHorizontalSpace(s string) string {
	return normalizeHorizontalSpace(s)
}

func normalizeHorizontalSpace(s string) string {
	needsChange := false
	for _, r := range s {
		if isZeroWidthRune(r) || (unicode.IsSpace(r) && r != '\n' && r != '\r' && r != ' ') {
			needsChange = true
			break
		}
	}
	if !needsChange {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if isZeroWidthRune(r) {
			continue
		}
		if unicode.IsSpace(r) && r != '\n' && r != '\r' {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func normalizeHorizontalSpaceWithOffsets(s string) (string, []int) {
	needsChange := false
	for _, r := range s {
		if isZeroWidthRune(r) || (unicode.IsSpace(r) && r != '\n' && r != '\r' && r != ' ') {
			needsChange = true
			break
		}
	}
	if !needsChange {
		return s, nil
	}
	offsetMap := make([]int, len(s)+1)
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		outPos := b.Len()
		r, sz := utf8.DecodeRuneInString(s[i:])
		for j := 0; j < sz; j++ {
			offsetMap[i+j] = outPos
		}
		if isZeroWidthRune(r) {
			// stripped
		} else if unicode.IsSpace(r) && r != '\n' && r != '\r' {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
		i += sz
	}
	offsetMap[len(s)] = b.Len()
	return b.String(), offsetMap
}

func normalizeMessageInput(m Message) Message {
	origText := m.Text
	normText, offMap := normalizeHorizontalSpaceWithOffsets(origText)
	m.Text = normText
	if len(m.Entities) > 0 {
		ents := make([]Entity, len(m.Entities))
		for i, e := range m.Entities {
			origStart := e.Offset
			origEnd := origStart + len(e.Label)
			wasAnchored := origStart >= 0 && origEnd >= origStart && origEnd <= len(origText) && origText[origStart:origEnd] == e.Label
			e.Label = normalizeHorizontalSpace(e.Label)
			e.URL = normalizeHorizontalSpace(e.URL)
			if offMap != nil {
				if wasAnchored || (origStart >= 0 && origStart <= len(origText)) {
					e.Offset = offMap[origStart]
				}
			}
			ents[i] = e
		}
		m.Entities = ents
	}
	if len(m.Buttons) > 0 {
		btns := make([]Button, len(m.Buttons))
		for i, btn := range m.Buttons {
			btn.Text = normalizeHorizontalSpace(btn.Text)
			btn.URL = normalizeHorizontalSpace(btn.URL)
			btns[i] = btn
		}
		m.Buttons = btns
	}
	return m
}

var urlBracketPairs = [][2]rune{
	{'(', ')'},
	{'（', '）'},
	{'[', ']'},
	{'【', '】'},
	{'{', '}'},
	{'《', '》'},
	{'「', '」'},
	{'『', '』'},
	{'“', '”'},
	{'‘', '’'},
}

// trimBalancedURL trims trailing sentence punctuation and any trailing closing
// brackets (), （）, [], 【】, {} (plus quote wrappers when opened immediately before
// the URL) that do not close a matching opening symbol inside raw.
func trimBalancedURL(raw string, precedingRune rune) string {
	usedPrecedingSingleQuote := false
	for len(raw) > 0 {
		r, size := utf8.DecodeLastRuneInString(raw)
		prefix := raw[:len(raw)-size]
		matchedPair := false
		for _, p := range urlBracketPairs {
			if r == p[1] {
				matchedPair = true
				if strings.Count(prefix, string(p[1])) >= strings.Count(prefix, string(p[0])) {
					raw = prefix
				} else {
					return raw
				}
				break
			}
		}
		if matchedPair {
			continue
		}
		switch r {
		case '\'':
			if (precedingRune == '\'' && !usedPrecedingSingleQuote) || strings.Count(prefix, "'") == 0 {
				if precedingRune == '\'' {
					usedPrecedingSingleQuote = true
				}
				raw = prefix
				continue
			}
		case ',', '.', ';', '!', '，', '。', '；', '！', '？', '、':
			raw = prefix
			continue
		case '?':
			if !strings.EqualFold(raw, "magnet:?") {
				raw = prefix
				continue
			}
		case ':', '：':
			lower := strings.ToLower(raw)
			if !strings.HasSuffix(lower, "http:") && !strings.HasSuffix(lower, "https:") &&
				!strings.HasSuffix(lower, "ed2k:") && !strings.HasSuffix(lower, "tg:") && !strings.HasSuffix(lower, "magnet:") {
				raw = prefix
				continue
			}
		}
		break
	}
	return raw
}

type urlSpan struct {
	start int
	end   int
	url   string
}

var urlNestableBracketPairs = [][2]rune{
	{'(', ')'},
	{'（', '）'},
	{'[', ']'},
	{'【', '】'},
	{'{', '}'},
}

func isFullWidthURLStopPunct(r rune) bool {
	switch r {
	case '，', '。', '；', '！', '？', '、':
		return true
	default:
		return false
	}
}

func isMagnetInternalHTTPParam(s string, start int, i int) bool {
	if len(s)-start < 8 || !strings.EqualFold(s[start:start+8], "magnet:?") {
		return false
	}
	lowerTail := strings.ToLower(s[i:])
	if !strings.HasPrefix(lowerTail, "http://") && !strings.HasPrefix(lowerTail, "https://") {
		return false
	}
	return magnetHTTPParamPrefixRe.MatchString(s[start:i])
}

func isAdjacentURLBoundaryAt(s string, start int, i int) bool {
	if i <= start || i >= len(s) {
		return false
	}
	if nextURLSchemeHead.MatchString(s[i:]) {
		if isMagnetInternalHTTPParam(s, start, i) {
			return false
		}
		return true
	}
	prevR, _ := utf8.DecodeLastRuneInString(s[:i])
	if strings.ContainsRune(",;|，。；！？、()（）[]【】{}", prevR) && sharePrefixPattern.MatchString(s[i:]) {
		return true
	}
	return false
}

func prevNonOpenWrapRune(s string, start int, i int) rune {
	pos := i
	for pos > start {
		r, sz := utf8.DecodeLastRuneInString(s[start:pos])
		if strings.ContainsRune("[(【「『（《\"'“‘`{", r) {
			pos -= sz
			continue
		}
		return r
	}
	return 0
}

// isOutOfURLPasscodeOrCommaBoundaryAt distinguishes host/path (!inQuery) from query string (inQuery):
//   - When !inQuery: breaks before Chinese passcode labels (提取码/访问码/密码 followed by :, ：, =,
//     whitespace, or opening brackets) AND before ASCII ',' followed immediately by an out-of-URL
//     passcode pattern (pwd/password/receive_code/提取码/访问码/密码) or a new URL protocol header.
//   - When inQuery (after '?'): breaks before out-of-URL Chinese passcode labels whose preceding
//     non-wrapper rune is NOT '?', '&', or '=' and whose follower is NOT '=' + adjacent URL-safe char
//     (e.g. "?ref=1提取码 ab12"), and before ',' + passcode followed by whitespace/bracket or '=' +
//     whitespace/open-bracket, while keeping in-query parameters like "?note=提取码=ab12" and "?note=pwd=ab12" intact.
func isOutOfURLPasscodeOrCommaBoundaryAt(s string, start int, i int, inQuery bool) bool {
	if i <= start || i >= len(s) {
		return false
	}
	tail := s[i:]
	if !inQuery {
		if outOfURLPathCNPassHead.MatchString(tail) {
			return true
		}
		if tail[0] == ',' && (outOfURLCommaPassHead.MatchString(tail) || outOfURLCommaNextURLHead.MatchString(tail)) {
			return true
		}
		return false
	}
	if inQueryCNPassHead.MatchString(tail) {
		prev := prevNonOpenWrapRune(s, start, i)
		if prev != '?' && prev != '&' && prev != '=' {
			return true
		}
	}
	if tail[0] == ',' && inQueryCommaPassHead.MatchString(tail) {
		return true
	}
	return false
}

func hasMatchingCloseBeforeURLStop(s string, urlStart int, inQuery bool, openPos int, openR, closeR rune) bool {
	_, firstSz := utf8.DecodeRuneInString(s[openPos:])
	depth := 1
	jInQuery := inQuery
	for j := openPos + firstSz; j < len(s); {
		r, sz := utf8.DecodeRuneInString(s[j:])
		if unicode.IsSpace(r) || isZeroWidthRune(r) || r == '<' || r == '>' || r == '"' || r == '\x60' {
			return false
		}
		if isAdjacentURLBoundaryAt(s, urlStart, j) || isOutOfURLPasscodeOrCommaBoundaryAt(s, urlStart, j, jInQuery) {
			return false
		}
		if r == '?' {
			jInQuery = true
		}
		if r == openR {
			depth++
		} else if r == closeR {
			depth--
			if depth == 0 {
				return true
			}
		}
		j += sz
	}
	return false
}

func scanNonED2KURLEnd(s string, start int, initSkip int) int {
	if loc := shareHostSlashSPattern.FindStringIndex(s[start:]); loc != nil && loc[0] == 0 {
		// Check adjacent protocol headers BEFORE consuming each share-code/query byte so
		// glued 115 links like "https://115cdn.com/s/aaahttps://115cdn.com/s/bbb" split cleanly before "https://".
		i := start + loc[1]
		inQuery := false
		for i < len(s) {
			if isAdjacentURLBoundaryAt(s, start, i) || isOutOfURLPasscodeOrCommaBoundaryAt(s, start, i, inQuery) {
				break
			}
			r, sz := utf8.DecodeRuneInString(s[i:])
			if r >= 0x80 || unicode.IsSpace(r) || isZeroWidthRune(r) || r == '<' || r == '>' || r == '"' || r == '\x60' {
				break
			}
			if r == '?' {
				inQuery = true
			}
			i += sz
		}
		return i
	}

	var depths [5]int
	insideOpen := func() bool {
		for _, d := range depths {
			if d > 0 {
				return true
			}
		}
		return false
	}

	inQuery := strings.Contains(s[start:min(len(s), start+initSkip)], "?")
	i := start
	for i < len(s) {
		r, sz := utf8.DecodeRuneInString(s[i:])
		if unicode.IsSpace(r) || isZeroWidthRune(r) || r == '<' || r == '>' || r == '"' || r == '\x60' {
			break
		}
		if i >= start+initSkip && (isAdjacentURLBoundaryAt(s, start, i) || isOutOfURLPasscodeOrCommaBoundaryAt(s, start, i, inQuery)) {
			break
		}
		if r == '?' {
			inQuery = true
		}

		handledBracket := false
		for pIdx, pair := range urlNestableBracketPairs {
			if r == pair[0] {
				if hasMatchingCloseBeforeURLStop(s, start, inQuery, i, pair[0], pair[1]) {
					depths[pIdx]++
					i += sz
					handledBracket = true
				}
				break
			}
			if r == pair[1] {
				if depths[pIdx] > 0 {
					depths[pIdx]--
					i += sz
					handledBracket = true
					break
				}
				// Unmatched closing bracket outside the URL terminates scanning.
				return i
			}
		}
		if handledBracket {
			continue
		}

		if !insideOpen() && isFullWidthURLStopPunct(r) {
			break
		}
		i += sz
	}
	return i
}

func isResourceURLToken(u string) bool {
	if hasASCIIPrefixFold(u, "magnet:?") {
		return len(u) > len("magnet:?")
	}
	if hasASCIIPrefixFold(u, "ed2k://") {
		_, _, _, _, ok := parseED2KLink(u)
		return ok
	}
	if hasASCIIPrefixFold(u, "tg://") {
		return false
	}
	return shareResourcePattern.MatchString(u)
}

func findURLSpans(s string, resourceOnly bool) []urlSpan {
	var spans []urlSpan
	pos := 0
	for pos < len(s) {
		loc := urlStartPattern.FindStringIndex(s[pos:])
		if loc == nil {
			break
		}
		start := pos + loc[0]
		matchPrefix := s[start : pos+loc[1]]
		if !strings.Contains(matchPrefix, ":") && start > 0 &&
			strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.-@/", rune(s[start-1])) {
			pos = start + 1
			continue
		}

		// ED2K protocol links use pipe-delimited structural grammar so filenames
		// containing spaces or parentheses (e.g. "Film Name (2024).mkv") never truncate,
		// while parseED2KLink validates optional p= / h= / s= / sources, extensions with strict ASCII byte checks.
		if hasASCIIPrefixFold(matchPrefix, "ed2k://") {
			if eloc := ed2kSpanScanPattern.FindStringIndex(s[start:]); eloc != nil && eloc[0] == 0 {
				end := start + eloc[1]
				candidateED2K := s[start:end]
				hasUnclosedTrailingPipe := end < len(s) && s[end] == '|'
				if !resourceOnly {
					if !hasUnclosedTrailingPipe {
						spans = append(spans, urlSpan{start: start, end: end, url: candidateED2K})
						pos = end
						continue
					}
				} else {
					if !hasUnclosedTrailingPipe {
						if _, _, _, _, ok := parseED2KLink(candidateED2K); ok {
							spans = append(spans, urlSpan{start: start, end: end, url: candidateED2K})
						}
					}
					pos = end
					continue
				}
			}
			if resourceOnly {
				pos = start + len(matchPrefix)
				continue
			}
		}

		rawEnd := scanNonED2KURLEnd(s, start, len(matchPrefix))
		var prevRune rune
		if start > 0 {
			prevRune, _ = utf8.DecodeLastRuneInString(s[:start])
		}
		trimmed := trimBalancedURL(s[start:rawEnd], prevRune)
		if trimmed == "" {
			pos = start + len(matchPrefix)
			continue
		}
		end := start + len(trimmed)
		if !resourceOnly || isResourceURLToken(trimmed) {
			spans = append(spans, urlSpan{start: start, end: end, url: trimmed})
		}
		pos = end
	}
	return spans
}

func hasAnyURL(s string) bool {
	return len(findURLSpans(normalizeHorizontalSpace(s), false)) > 0
}

func collectBalancedURLSpans(s string) [][2]int {
	found := findURLSpans(s, false)
	if len(found) == 0 {
		return nil
	}
	spans := make([][2]int, len(found))
	for i, sp := range found {
		spans[i] = [2]int{sp.start, sp.end}
	}
	return spans
}

func stripAllURLs(text string) string {
	text = normalizeHorizontalSpace(text)
	if text == "" {
		return ""
	}
	spans := findURLSpans(text, false)
	if len(spans) == 0 {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	copied := 0
	for _, sp := range spans {
		if sp.start < copied {
			continue
		}
		b.WriteString(text[copied:sp.start])
		b.WriteByte(' ')
		copied = sp.end
	}
	b.WriteString(text[copied:])
	return b.String()
}

func matchingPasscodeWrapperClose(open rune) (rune, bool) {
	switch open {
	case '[':
		return ']', true
	case '(':
		return ')', true
	case '{':
		return '}', true
	case '【':
		return '】', true
	case '「':
		return '」', true
	case '『':
		return '』', true
	case '（':
		return '）', true
	case '《':
		return '》', true
	case '"':
		return '"', true
	case '\'':
		return '\'', true
	case '“':
		return '”', true
	case '‘':
		return '’', true
	case '`':
		return '`', true
	default:
		return 0, false
	}
}

func isAnyPasscodeCloseWrapper(r rune) bool {
	return strings.ContainsRune("])}\"'`】」』）》”’", r)
}

func expandPasscodeMatchBounds(s string, loc []int, eatLeadingSeparators bool) (int, int) {
	start, end := loc[0], loc[1]
	codeStart := loc[2]
	if codeStart < start {
		codeStart = start
	}
	// 1. Close any inner wrappers opened between the passcode keyword/separator and codeStart (e.g. pwd=[ ab12 ]).
	openWrappers := 0
	for _, r := range s[start:codeStart] {
		if _, ok := matchingPasscodeWrapperClose(r); ok {
			openWrappers++
		}
	}
	for openWrappers > 0 && end < len(s) {
		trimmedRight := strings.TrimLeftFunc(s[end:], unicode.IsSpace)
		if len(trimmedRight) == 0 {
			break
		}
		r, sz := utf8.DecodeRuneInString(trimmedRight)
		if !isAnyPasscodeCloseWrapper(r) {
			break
		}
		end = len(s) - len(trimmedRight) + sz
		openWrappers--
	}

	// 2. Consume balanced outer wrappers enclosing the entire key=value segment (e.g. (pwd=[ ab12 ])).
	for {
		leftTrim := strings.TrimRightFunc(s[:start], unicode.IsSpace)
		rightTrim := strings.TrimLeftFunc(s[end:], unicode.IsSpace)
		if len(leftTrim) == 0 || len(rightTrim) == 0 {
			break
		}
		openR, openSz := utf8.DecodeLastRuneInString(leftTrim)
		closeR, closeSz := utf8.DecodeRuneInString(rightTrim)
		if wantClose, ok := matchingPasscodeWrapperClose(openR); ok && closeR == wantClose {
			start = len(leftTrim) - openSz
			end = len(s) - len(rightTrim) + closeSz
			continue
		}
		break
	}

	if eatLeadingSeparators {
		for start > 0 {
			r, sz := utf8.DecodeLastRuneInString(s[:start])
			if unicode.IsSpace(r) || strings.ContainsRune(",，;；|/?&=-", r) {
				start -= sz
				continue
			}
			break
		}
	}
	return start, end
}

var (
	cnPasscodeKeywords          = []string{"提取码", "访问码", "密码"}
	tightPasscodeNegations      = []string{"不需要", "无需", "不需", "没有", "免", "无"}
	negatedPasscodeExemptSpecs  = map[string]bool{
		"4320p": true, "2160p": true, "1440p": true, "1080p": true, "1080i": true,
		"720p": true, "576p": true, "480p": true, "4k": true, "8k": true,
		"hdr": true, "hdr10": true, "hdr10+": true, "hlg": true, "dv": true, "dovi": true,
		"remux": true, "bluray": true, "blu-ray": true, "bdrip": true, "bdmv": true,
		"webrip": true, "web-dl": true, "webdl": true, "dvdrip": true, "hdtv": true,
		"x264": true, "x265": true, "h264": true, "h265": true, "hevc": true, "avc": true, "av1": true,
		"aac": true, "ac3": true, "ac-3": true, "eac3": true, "e-ac3": true, "e-ac-3": true,
		"ddp": true, "flac": true, "dts": true, "dts-hd": true, "truehd": true, "atmos": true,
		"10bit": true, "60fps": true, "60帧": true, "120fps": true, "120帧": true,
	}
)

// isRejectedPasscodeSchemeMatch protects URL protocol headers (http://, https://, tg://,
// ed2k://, ftp://, magnet:?, bare 115 share hosts) from ever being consumed as passcodes.
func isRejectedPasscodeSchemeMatch(s string, loc []int, offset int, rawStart, rawEnd int, schemeSpans [][]int) bool {
	if len(loc) < 4 || loc[0] < 0 || loc[2] < 0 || loc[3] <= loc[2] || loc[3] > len(s) {
		return true
	}
	matchStart, matchEnd := loc[0], loc[1]
	codeStart, codeEnd := loc[2], loc[3]
	code := s[codeStart:codeEnd]

	if matchStart == offset && offset > 0 && isASCIIAlphaNumByte(s[matchStart]) && isASCIIAlphaNumByte(s[matchStart-1]) &&
		!strings.ContainsAny(s[matchStart:codeStart], ":：=") {
		return true
	}

	if strings.HasPrefix(s[codeEnd:], "://") {
		return true
	}
	if strings.EqualFold(code, "magnet") && strings.HasPrefix(s[codeEnd:], ":?") {
		return true
	}
	if shareHostSlashSPattern.MatchString(s[codeStart:]) {
		return true
	}

	lo := min(matchStart, rawStart)
	hi := max(matchEnd, rawEnd)
	for _, sp := range schemeSpans {
		if sp[1] > lo && sp[0] < hi {
			return true
		}
	}
	return false
}

func findCNPasscodeKeywordBounds(s string, matchStart, codeStart int) (kwStart, kwEnd int, ok bool) {
	if matchStart < 0 || codeStart < matchStart || codeStart > len(s) {
		return 0, 0, false
	}
	sub := s[matchStart:codeStart]
	kwOffset := -1
	kwLen := 0
	for _, kw := range cnPasscodeKeywords {
		if idx := strings.Index(sub, kw); idx >= 0 && (kwOffset < 0 || idx < kwOffset) {
			kwOffset = idx
			kwLen = len(kw)
		}
	}
	if kwOffset < 0 {
		return 0, 0, false
	}
	kwStart = matchStart + kwOffset
	return kwStart, kwStart + kwLen, true
}

// isStandaloneNegatedPasscode reports whether kwStart is immediately preceded (with zero
// intervening whitespace or punctuation) by a standalone negation phrase (无需/不需要/不需/没有/免/无)
// whose own preceding rune (if any) is neither a letter nor a digit.
func isStandaloneNegatedPasscode(s string, kwStart int) bool {
	if kwStart < 0 || kwStart > len(s) {
		return false
	}
	beforeKw := s[:kwStart]
	for _, neg := range tightPasscodeNegations {
		if strings.HasSuffix(beforeKw, neg) {
			beforeNeg := beforeKw[:len(beforeKw)-len(neg)]
			if len(beforeNeg) == 0 {
				return true
			}
			prevR, _ := utf8.DecodeLastRuneInString(beforeNeg)
			return !(unicode.IsLetter(prevR) || unicode.IsDigit(prevR))
		}
	}
	return false
}

func isTightlyNegatedPasscodeKeyword(s string, matchStart, codeStart int) bool {
	kwStart, _, ok := findCNPasscodeKeywordBounds(s, matchStart, codeStart)
	if !ok {
		return false
	}
	return isStandaloneNegatedPasscode(s, kwStart)
}

// isExemptNegatedDisplaySpecToken returns true ONLY when a display/cache passcode match is:
//  1. Preceded by a standalone tight negation phrase (isStandaloneNegatedPasscode == true,
//     so titles like "虚无 提取码 ab12" or "虚无提取码 ab12" are NEVER exempted);
//  2. Separated from the keyword strictly by whitespace (no ':', '：', '=', quotes, or brackets); AND
//  3. Capturing a whitelisted pure technical media specification token (e.g. 1080P, 4K, HDR10+, 60帧),
//     so random passcodes like "无需密码 ab12" are still stripped completely.
func isExemptNegatedDisplaySpecToken(s string, loc []int) bool {
	if len(loc) < 4 || loc[0] < 0 || loc[2] < 0 || loc[3] <= loc[2] || loc[3] > len(s) {
		return false
	}
	kwStart, kwEnd, ok := findCNPasscodeKeywordBounds(s, loc[0], loc[2])
	if !ok || !isStandaloneNegatedPasscode(s, kwStart) {
		return false
	}
	for _, r := range s[kwEnd:loc[2]] {
		if !unicode.IsSpace(r) {
			return false
		}
	}
	token := s[loc[2]:loc[3]]
	if strings.HasPrefix(s[loc[3]:], "+") && (loc[3]+1 == len(s) || !isASCIIAlphaNumByte(s[loc[3]+1])) {
		if negatedPasscodeExemptSpecs[strings.ToLower(token+"+")] {
			return true
		}
	}
	if strings.HasPrefix(s[loc[3]:], "帧") {
		if negatedPasscodeExemptSpecs[strings.ToLower(token)+"帧"] {
			return true
		}
	}
	return negatedPasscodeExemptSpecs[strings.ToLower(token)]
}

func isRejectedPasscodeDisplayMatch(s string, loc []int, offset int, rawStart, rawEnd int, schemeSpans [][]int) bool {
	if isRejectedPasscodeSchemeMatch(s, loc, offset, rawStart, rawEnd, schemeSpans) {
		return true
	}
	return isExemptNegatedDisplaySpecToken(s, loc)
}

func isRejectedPasscodeExtractMatch(s string, loc []int, offset int, rawStart, rawEnd int, schemeSpans [][]int) bool {
	if isRejectedPasscodeSchemeMatch(s, loc, offset, rawStart, rawEnd, schemeSpans) {
		return true
	}
	return isTightlyNegatedPasscodeKeyword(s, loc[0], loc[2])
}

func advancePasscodeOffsetOneRune(s string, pos int) int {
	if pos >= len(s) {
		return len(s)
	}
	_, rw := utf8.DecodeRuneInString(s[pos:])
	if rw <= 0 {
		rw = 1
	}
	return pos + rw
}

// stripDisplayPasscodesPreURL runs ONLY during display/cache sanitization (never prior
// to URL/passcode extraction). It strips passcode snippets before stripAllURLs so
// unencoded spaces/brackets inside URL query strings (such as "?note=pwd=[ ab12 ]" or
// "?note=提取码=[ ab12 ]") never leave trailing code tokens or broken URL fragments behind,
// while protecting real URL protocol prefixes (such as "无需密码 https://..." or "密码：https://...").
func stripDisplayPasscodesPreURL(s string) string {
	s = normalizeHorizontalSpace(s)
	if s == "" {
		return ""
	}
	offset := 0
	for offset < len(s) {
		rel := passcode.FindStringSubmatchIndex(s[offset:])
		if rel == nil {
			break
		}
		loc := [4]int{offset + rel[0], offset + rel[1], offset + rel[2], offset + rel[3]}
		rawStart, rawEnd := expandPasscodeMatchBounds(s, loc[:], false)
		schemeSpans := knownURLSchemePrefixRe.FindAllStringIndex(s, -1)
		if isRejectedPasscodeDisplayMatch(s, loc[:], offset, rawStart, rawEnd, schemeSpans) {
			offset = advancePasscodeOffsetOneRune(s, loc[0])
			continue
		}
		codeStart := loc[2]
		if codeStart > len(s) {
			codeStart = rawEnd
		}
		checkStart := rawStart
		for checkStart < codeStart && s[checkStart] == ' ' {
			checkStart++
		}
		tokStart := checkStart
		for tokStart > 0 {
			r, sz := utf8.DecodeLastRuneInString(s[:tokStart])
			if unicode.IsSpace(r) {
				break
			}
			tokStart -= sz
		}
		if tokStart < checkStart && urlStartPattern.MatchString(s[tokStart:checkStart]) {
			start, end := checkStart, rawEnd
			atTokenEnd := end >= len(s)
			if !atTokenEnd {
				nextR, _ := utf8.DecodeRuneInString(s[end:])
				atTokenEnd = unicode.IsSpace(nextR)
			}
			if atTokenEnd {
				for start > tokStart && (s[start-1] == '=' || s[start-1] == '&' || s[start-1] == ',') {
					start--
				}
				if start > tokStart && s[start-1] == '?' && !strings.EqualFold(s[tokStart:start], "magnet:?") {
					start--
				}
			}
			s = s[:start] + s[end:]
			offset = start
			continue
		}
		start, end := expandPasscodeMatchBounds(s, loc[:], true)
		if isRejectedPasscodeDisplayMatch(s, loc[:], offset, start, end, schemeSpans) {
			offset = advancePasscodeOffsetOneRune(s, loc[0])
			continue
		}
		if start > 0 && end < len(s) && s[start-1] == '.' && s[end] == '.' {
			replaceStart := start - 1
			s = s[:replaceStart] + s[end:]
			offset = replaceStart
		} else {
			s = s[:start] + " " + s[end:]
			offset = start + 1
		}
	}
	return s
}

func stripURLsAndPasscodesForDisplay(text string) string {
	text = normalizeHorizontalSpace(text)
	cleaned := stripDisplayPasscodesPreURL(text)
	cleaned = stripAllURLs(cleaned)
	return stripPasscodeSnippets(cleaned)
}

func stripPasscodeSnippets(s string) string {
	s = normalizeHorizontalSpace(s)
	if s == "" {
		return ""
	}
	offset := 0
	for offset < len(s) {
		rel := passcode.FindStringSubmatchIndex(s[offset:])
		if rel == nil {
			break
		}
		loc := [4]int{offset + rel[0], offset + rel[1], offset + rel[2], offset + rel[3]}
		start, end := expandPasscodeMatchBounds(s, loc[:], true)
		schemeSpans := knownURLSchemePrefixRe.FindAllStringIndex(s, -1)
		if isRejectedPasscodeDisplayMatch(s, loc[:], offset, start, end, schemeSpans) {
			offset = advancePasscodeOffsetOneRune(s, loc[0])
			continue
		}
		if start > 0 && end < len(s) && s[start-1] == '.' && s[end] == '.' {
			replaceStart := start - 1
			s = s[:replaceStart] + s[end:]
			offset = replaceStart
		} else {
			s = s[:start] + " " + s[end:]
			offset = start + 1
		}
	}
	s = passcodeEmptyStrip.ReplaceAllString(s, " ")
	return s
}

func trimUnmatchedEdgeBrackets(s string) string {
	pairs := [][2]rune{{'(', ')'}, {'[', ']'}, {'{', '}'}, {'（', '）'}, {'【', '】'}, {'「', '」'}, {'『', '』'}}
	changed := true
	for changed && s != "" {
		changed = false
		s = strings.TrimSpace(s)
		if s == "" {
			break
		}
		firstR, firstSz := utf8.DecodeRuneInString(s)
		for _, p := range pairs {
			if firstR == p[1] && strings.Count(s, string(p[1])) > strings.Count(s, string(p[0])) {
				s = s[firstSz:]
				changed = true
				break
			}
		}
		if changed || s == "" {
			continue
		}
		lastR, lastSz := utf8.DecodeLastRuneInString(s)
		for _, p := range pairs {
			if lastR == p[0] && strings.Count(s, string(p[0])) > strings.Count(s, string(p[1])) {
				s = s[:len(s)-lastSz]
				changed = true
				break
			}
		}
	}
	return s
}

// SanitizeDisplayText uniformly normalizes Unicode horizontal spaces and zero-width
// characters, then strips any embedded HTTP/ED2K/magnet/tg URLs and
// password/pwd/receive_code/提取码/访问码/密码 snippets (including bracket/quote-wrapped
// passcodes like pwd=[ ab12 ] or pwd=[　ab12　]) from display fields before populating
// Title, Remark, RawText, or persisting search_cache.items_json.
func SanitizeDisplayText(text string) string {
	cleaned := stripURLsAndPasscodesForDisplay(text)
	for {
		next := emptyBracketsStrip.ReplaceAllString(cleaned, " ")
		if next == cleaned {
			break
		}
		cleaned = next
	}
	cleaned = trimUnmatchedEdgeBrackets(cleaned)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	cleaned = openBracketSpaceStrip.ReplaceAllString(cleaned, "$1")
	cleaned = closeBracketSpaceStrip.ReplaceAllString(cleaned, "$1")
	return strings.Trim(cleaned, " -|/:：,，;；?&=")
}

// SanitizeMultilineText sanitizes each line via SanitizeDisplayText while preserving
// newline boundaries between distinct lines/fields so clause-scoped negation never leaks across fields.
func SanitizeMultilineText(text string) string {
	text = normalizeHorizontalSpace(text)
	if !strings.ContainsAny(text, "\r\n") {
		return SanitizeDisplayText(text)
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		if cleaned := SanitizeDisplayText(ln); cleaned != "" {
			out = append(out, cleaned)
		}
	}
	return strings.Join(out, "\n")
}

// CleanDisplayTitle is kept as an alias for SanitizeDisplayText.
func CleanDisplayTitle(title string) string {
	return SanitizeDisplayText(title)
}

func isClauseDelimiterRune(r rune) bool {
	switch r {
	case ',', '，', ';', '；', '。', '！', '？', '!', '?', '\r', '\n', '|', '｜', '(', ')', '（', '）', '[', ']', '【', '】':
		return true
	default:
		return false
	}
}

func matchBoundedTechTokenAtStart(s string) int {
	loc := negTechTokenStartRe.FindStringIndex(s)
	if loc == nil || loc[0] != 0 || loc[1] <= 0 {
		return 0
	}
	end := loc[1]
	if isASCIIAlphaNumByte(s[end-1]) && end < len(s) && isASCIIAlphaNumByte(s[end]) {
		return 0
	}
	return end
}

func stripNegatedTechSpecsState(text string) (string, bool) {
	text = normalizeHorizontalSpace(text)
	if text == "" {
		return "", false
	}
	src := inlineSynopsisTail.ReplaceAllString(text, " ")
	var out strings.Builder
	out.Grow(len(src))
	inNegation := false
	i := 0
	for i < len(src) {
		r, rSz := utf8.DecodeRuneInString(src[i:])
		if isClauseDelimiterRune(r) {
			inNegation = false
			out.WriteRune(r)
			i += rSz
			continue
		}

		// 1. Check negation triggers FIRST (so 不含 / 没有 / 不支持 never trigger 含 / 有 / 支持).
		negLen := 0
		if loc := negTriggerCNRe.FindStringIndex(src[i:]); loc != nil && loc[0] == 0 {
			negLen = loc[1]
		} else if i == 0 || !isASCIIAlphaNumByte(src[i-1]) {
			if loc := negTriggerENRe.FindStringIndex(src[i:]); loc != nil && loc[0] == 0 {
				negLen = loc[1]
			}
		}
		if negLen > 0 {
			afterNeg := i + negLen
			if qLoc := negQualifierSkipRe.FindStringIndex(src[afterNeg:]); qLoc != nil && qLoc[0] == 0 {
				afterNeg += qLoc[1]
			}
			if inNegation || matchBoundedTechTokenAtStart(src[afterNeg:]) > 0 {
				inNegation = true
				out.WriteByte(' ')
				i = afterNeg
				continue
			}
		}

		// 2. When inside a negation clause, positive transition words end negation scope.
		if inNegation {
			turnLen := 0
			if loc := posTurnCNRe.FindStringIndex(src[i:]); loc != nil && loc[0] == 0 {
				turnLen = loc[1]
			} else if i == 0 || !isASCIIAlphaNumByte(src[i-1]) {
				if loc := posTurnENRe.FindStringIndex(src[i:]); loc != nil && loc[0] == 0 {
					turnLen = loc[1]
				}
			}
			if turnLen > 0 {
				inNegation = false
				out.WriteString(src[i : i+turnLen])
				i += turnLen
				continue
			}

			// 3. Blank out any bounded technical keyword within active negation scope.
			leftOK := !isASCIIAlphaNumByte(src[i]) || i == 0 || !isASCIIAlphaNumByte(src[i-1])
			if leftOK {
				if tokLen := matchBoundedTechTokenAtStart(src[i:]); tokLen > 0 {
					out.WriteByte(' ')
					i += tokLen
					continue
				}
			}
		}

		out.WriteRune(r)
		i += rSz
	}

	rawOut := out.String()
	if !strings.ContainsAny(rawOut, "\r\n") {
		return strings.Join(strings.Fields(rawOut), " "), inNegation
	}
	rawLines := strings.Split(strings.ReplaceAll(rawOut, "\r\n", "\n"), "\n")
	cleanLines := make([]string, 0, len(rawLines))
	for _, ln := range rawLines {
		if collapsed := strings.Join(strings.Fields(ln), " "); collapsed != "" {
			cleanLines = append(cleanLines, collapsed)
		}
	}
	return strings.Join(cleanLines, "\n"), inNegation
}

func endsInOpenNegation(text string) bool {
	_, open := stripNegatedTechSpecsState(text)
	return open
}

// StripNegatedTechSpecs removes synopsis fields and clause-scoped negated technical
// tokens (e.g. "备注：无 4K HDR", "不含 4K/HDR/杜比视界", "no 4K HDR", while preserving
// positive clauses after commas, newlines, or turn words like "无杜比视界，含4K HDR").
func StripNegatedTechSpecs(text string) string {
	cleaned, _ := stripNegatedTechSpecsState(text)
	return cleaned
}

func isDecorativeEdgeRune(r rune) bool {
	if unicode.IsSpace(r) || r == '\uFE0F' || r == '\uFE0E' || r == '\u200D' {
		return true
	}
	if unicode.IsLetter(r) || unicode.IsNumber(r) {
		return false
	}
	switch r {
	case '[', ']', '(', ')', '【', '】', '（', '）', '《', '》', '「', '」', '『', '』', '+':
		return false
	}
	if r > unicode.MaxASCII {
		return true
	}
	return strings.ContainsRune("-|/:,;•·", r)
}

func trimDecorativeEdges(s string) string {
	return strings.TrimFunc(s, isDecorativeEdgeRune)
}

func trimLeadingTitleSpaceAndSep(s string) string {
	return strings.TrimLeftFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || isZeroWidthRune(r) || strings.ContainsRune("-—–·•|｜/>:：", r)
	})
}

func stripLeadingTitleNumber(s string) string {
	if loc := leadingTitleNumberPrefix.FindStringIndex(s); loc != nil && loc[0] == 0 && loc[1] > 0 {
		end := loc[1]
		if s[end-1] == '.' {
			if end >= len(s) {
				return s
			}
			nextR, _ := utf8.DecodeRuneInString(s[end:])
			isListDotFollower := unicode.IsSpace(nextR) || isZeroWidthRune(nextR) || nextR >= 0x80 ||
				isLeadingDecorativeSymbolRune(nextR) || strings.ContainsRune("[({<\"'`-—–·•|/>", nextR)
			if !isListDotFollower {
				return s
			}
		}
		if s[0] == '#' && end < len(s) && isASCIIAlphaNumByte(s[end]) {
			return s
		}
		return s[end:]
	}
	return s
}

func isLeadingListNumberSymbolRune(r rune) bool {
	return r == '\u20E3' || r == 0x1F51F ||
		(r >= 0x2460 && r <= 0x249B) || (r >= 0x24EA && r <= 0x24FF) ||
		(r >= 0x2776 && r <= 0x2793) || (r >= 0x3220 && r <= 0x3229) ||
		(r >= 0x3251 && r <= 0x325F) || (r >= 0x3280 && r <= 0x3289) ||
		(r >= 0x32B1 && r <= 0x32BF)
}

func isLeadingNonNumberDecorativeSymbolRune(r rune) bool {
	if isLeadingListNumberSymbolRune(r) {
		return false
	}
	if r == '\uFE0F' || r == '\uFE0E' || r == '\u200D' || isZeroWidthRune(r) {
		return true
	}
	if unicode.Is(unicode.So, r) || unicode.Is(unicode.Sk, r) {
		return true
	}
	if (r >= 0x249C && r <= 0x24E9) || (r >= 0x322A && r <= 0x3250) ||
		(r >= 0x3260 && r <= 0x327F) || (r >= 0x328A && r <= 0x32B0) ||
		(r >= 0x32C0 && r <= 0x32FF) || (r >= 0x1F100 && r <= 0x1F2FF) {
		return true
	}
	return false
}

func isLeadingDecorativeSymbolRune(r rune) bool {
	return isLeadingListNumberSymbolRune(r) || isLeadingNonNumberDecorativeSymbolRune(r)
}

func hasLeadingItemNumber(s string) bool {
	cur := normalizeHorizontalSpace(s)
	for cur != "" {
		if after := stripLeadingTitleNumber(cur); after != cur {
			return true
		}
		prev := cur
		cur = trimLeadingTitleSpaceAndSep(cur)
		cur = strings.TrimLeftFunc(cur, func(r rune) bool {
			return unicode.IsSpace(r) || isLeadingNonNumberDecorativeSymbolRune(r)
		})
		if loc := leadingBracketMediaPrefix.FindStringIndex(cur); loc != nil && loc[0] == 0 && loc[1] > 0 {
			cur = cur[loc[1]:]
		}
		if cur == prev {
			break
		}
	}
	return false
}

func hasLeadingTitleKey(s string) bool {
	cur := normalizeHorizontalSpace(s)
	for cur != "" {
		if cardTitleKeyPrefix.MatchString(cur) {
			return true
		}
		prev := cur
		cur = trimLeadingTitleSpaceAndSep(cur)
		cur = stripLeadingTitleNumber(cur)
		cur = strings.TrimLeftFunc(cur, func(r rune) bool {
			return unicode.IsSpace(r) || isLeadingDecorativeSymbolRune(r)
		})
		if loc := leadingBracketMediaPrefix.FindStringIndex(cur); loc != nil && loc[0] == 0 && loc[1] > 0 {
			cur = cur[loc[1]:]
		}
		cur = strings.TrimLeftFunc(cur, unicode.IsSpace)
		if cur == prev {
			break
		}
	}
	return false
}

// stripLeadingTitleDecorationsMode repeatedly peels leading whitespace/separators,
// optional list numbers (when stripListNumbers == true; dotted "^\d+\." is stripped
// ONLY when followed by whitespace or non-ASCII/decorative runes so dotted titles
// like "12.Monkeys" and "24.S01" stay intact), decorative emojis/symbols, bracketed
// media-type tags ([剧集], 【电影】, 【动漫】), and title field prefixes (片名/剧名/Title/Name:)
// until reaching a fixed point.
func stripLeadingTitleDecorationsMode(s string, stripListNumbers bool) string {
	cur := normalizeHorizontalSpace(s)
	for cur != "" {
		prev := cur
		cur = trimLeadingTitleSpaceAndSep(cur)
		if stripListNumbers {
			cur = stripLeadingTitleNumber(cur)
		}
		cur = strings.TrimLeftFunc(cur, func(r rune) bool {
			if unicode.IsSpace(r) {
				return true
			}
			if stripListNumbers {
				return isLeadingDecorativeSymbolRune(r)
			}
			return isLeadingNonNumberDecorativeSymbolRune(r)
		})
		if loc := leadingBracketMediaPrefix.FindStringIndex(cur); loc != nil && loc[0] == 0 && loc[1] > 0 {
			cur = cur[loc[1]:]
		}
		cur = strings.TrimLeftFunc(cur, unicode.IsSpace)
		if loc := cardTitleKeyPrefix.FindStringIndex(cur); loc != nil && loc[0] == 0 && loc[1] > 0 {
			cur = cur[loc[1]:]
		}
		if cur == prev {
			break
		}
	}
	return strings.TrimSpace(cur)
}

func stripLeadingTitleDecorations(s string) string {
	return stripLeadingTitleDecorationsMode(s, true)
}

func trimNonAlphaNum(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
}

func isGenericAnchorText(s string) bool {
	cleaned := trimNonAlphaNum(CleanDisplayTitle(s))
	if cleaned == "" {
		return true
	}
	return genericAnchorExact.MatchString(cleaned)
}

func isCardBoilerplateLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || !hasAlphaNumRune(trimmed) {
		return true
	}
	rest := paginationSnippet.ReplaceAllString(trimmed, " ")
	rest = remainingSnippet.ReplaceAllString(rest, " ")
	return !hasAlphaNumRune(rest)
}

func hasMovieMarker(s string) bool {
	return movieLabel.MatchString(s) || tmdbMovieURL.MatchString(s)
}

func hasTVMarker(s string) bool {
	return tvLabel.MatchString(s) || tmdbTVURL.MatchString(s)
}

func countDistinctTMDBIDs(raw string) int {
	matches := tmdbLabel.FindAllStringSubmatch(raw, -1)
	if len(matches) == 0 {
		return 0
	}
	seen := make(map[string]bool, len(matches))
	for _, m := range matches {
		if len(m) > 1 && m[1] != "" {
			seen[m[1]] = true
		}
	}
	return len(seen)
}

// extractRawValidationTags extracts all TMDB IDs (including raw themoviedb.org/movie/<id>,
// themoviedb.org/tv/<id>, TMDB:<id>, TMDB：<id>) and explicit media-type markers
// ([电影], [剧集], 类型：电影, 类型:电影, 类型：剧集, 分类：电影, 分类：剧集) BEFORE URL/display sanitization.
func extractRawValidationTags(raw string) string {
	raw = normalizeHorizontalSpace(raw)
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	var parts []string
	seen := make(map[string]bool, 4)
	addTag := func(tag string) {
		if tag != "" && !seen[tag] {
			seen[tag] = true
			parts = append(parts, tag)
		}
	}
	for _, m := range tmdbLabel.FindAllStringSubmatch(raw, -1) {
		if len(m) > 1 && m[1] != "" {
			addTag("TMDB:" + m[1])
		}
	}
	if hasMovieMarker(raw) {
		addTag("[电影]")
	}
	if hasTVMarker(raw) {
		addTag("[剧集]")
	}
	return strings.Join(parts, " ")
}

func extractMediaOnlyTags(raw string) string {
	raw = normalizeHorizontalSpace(raw)
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	var parts []string
	if hasMovieMarker(raw) {
		parts = append(parts, "[电影]")
	}
	if hasTVMarker(raw) {
		parts = append(parts, "[剧集]")
	}
	return strings.Join(parts, " ")
}

func hasConflictingTMDBOrMedia(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if (hasMovieMarker(a) && hasTVMarker(b)) || (hasTVMarker(a) && hasMovieMarker(b)) {
		return true
	}
	aMatches := tmdbLabel.FindAllStringSubmatch(a, -1)
	bMatches := tmdbLabel.FindAllStringSubmatch(b, -1)
	if len(aMatches) > 0 && len(bMatches) > 0 {
		aSet := make(map[string]bool, len(aMatches))
		for _, m := range aMatches {
			if len(m) > 1 && m[1] != "" {
				aSet[m[1]] = true
			}
		}
		for _, m := range bMatches {
			if len(m) > 1 && m[1] != "" && !aSet[m[1]] {
				return true
			}
		}
	}
	return false
}

func cleanSpecSuffixForTitle(spec string) string {
	s := trimDecorativeEdges(SanitizeDisplayText(spec))
	if cardSizeKeyPrefix.MatchString(s) {
		after := trimDecorativeEdges(cardSizeKeyPrefix.ReplaceAllString(s, ""))
		if sizeLabel.ReplaceAllString(after, "") == "" || !hasAlphaNumRune(sizeLabel.ReplaceAllString(after, "")) {
			return ""
		}
	}
	if cardSpecKeyPrefix.MatchString(s) {
		s = trimDecorativeEdges(cardSpecKeyPrefix.ReplaceAllString(s, ""))
	}
	return s
}

func stripSharedSpecTokens(stripped string, includeSubItems bool, includeButtonNoise bool) string {
	stripped = normalizeHorizontalSpace(stripped)
	if cardSpecKeyPrefix.MatchString(stripped) {
		stripped = cardSpecKeyPrefix.ReplaceAllString(stripped, " ")
	}
	if cardSizeKeyPrefix.MatchString(stripped) {
		stripped = cardSizeKeyPrefix.ReplaceAllString(stripped, " ")
	}
	stripped = stripPrefixedGapSizes(stripped)
	stripped = gapPrefixedSize.ReplaceAllString(stripped, " ")
	if includeSubItems {
		stripped = ed2kSubItemCN.ReplaceAllString(stripped, " ")
		stripped = buttonDiscScopeCN.ReplaceAllString(stripped, " ")
		stripped = stripMixedBounded(stripped, ed2kSubItemASCII)
		stripped = stripMixedBounded(stripped, buttonDiscScopeASCII)
	}
	stripped = gapMetadataCN.ReplaceAllString(stripped, " ")
	stripped = specEditionSuffixCN.ReplaceAllString(stripped, " ")
	stripped = stripMixedBounded(stripped, specFrameBitToken)
	stripped = stripASCIIBounded(stripped, gapMetadataASCII)
	if includeButtonNoise {
		stripped = genericButtonNoise.ReplaceAllString(stripped, " ")
		stripped = stripASCIIBounded(stripped, ed2kIndexTokenASCII)
	}
	for {
		next := orphanEditionTokenCN.ReplaceAllString(stripped, " ")
		if next == stripped {
			break
		}
		stripped = next
	}
	return stripped
}

func hasSubstantiveButtonWorkTitle(raw string) bool {
	raw = normalizeHorizontalSpace(raw)
	cleaned := trimDecorativeEdges(SanitizeDisplayText(stripLeadingTitleDecorations(raw)))
	cleaned = trimDecorativeEdges(stripLeadingTitleDecorations(cleaned))
	if cleaned == "" || isGenericAnchorText(cleaned) {
		return false
	}
	if isCardSpecOrSubItem(raw) || isCardSpecOrSubItem(cleaned) {
		return false
	}
	stripped := cleaned
	stripped = movieBracketLabel.ReplaceAllString(stripped, " ")
	stripped = tvBracketLabel.ReplaceAllString(stripped, " ")
	stripped = movieFieldLabel.ReplaceAllString(stripped, " ")
	stripped = tvFieldLabel.ReplaceAllString(stripped, " ")
	stripped = tmdbLabel.ReplaceAllString(stripped, " ")
	stripped = stripSharedSpecTokens(stripped, true, true)
	stripped = stripLeadingTitleDecorations(stripped)
	stripped = trimDecorativeEdges(SanitizeDisplayText(stripped))
	if stripped == "" || isGenericAnchorText(stripped) {
		return false
	}
	return hasAlphaNumRune(stripped)
}

func isCardSpecOrSubItem(s string) bool {
	s = normalizeHorizontalSpace(s)
	cleaned := trimDecorativeEdges(SanitizeDisplayText(s))
	if cleaned == "" || isGenericAnchorText(cleaned) {
		return false
	}
	if hasMovieMarker(s) || hasTVMarker(s) || tmdbLabel.MatchString(s) ||
		hasMovieMarker(cleaned) || hasTVMarker(cleaned) || tmdbLabel.MatchString(cleaned) {
		return false
	}
	stripped := stripSharedSpecTokens(cleaned, true, false)
	return !hasAlphaNumRune(stripped)
}

func isCardContinuationLine(line string) bool {
	line = normalizeHorizontalSpace(line)
	rawTrimmed := strings.TrimSpace(line)
	if rawTrimmed == "" {
		return false
	}
	rawDecorTrimmed := trimDecorativeEdges(rawTrimmed)
	if cardSpecKeyPrefix.MatchString(rawDecorTrimmed) || cardSizeKeyPrefix.MatchString(rawDecorTrimmed) || cardMetaKeyPrefix.MatchString(rawDecorTrimmed) {
		return true
	}
	if hasAnyURL(rawDecorTrimmed) || hasResourceLink(rawDecorTrimmed) {
		withoutURL := strings.TrimSpace(stripURLsAndPasscodesForDisplay(rawDecorTrimmed))
		if withoutURL == "" || keyOnlyLinePattern.MatchString(withoutURL) {
			return true
		}
	}
	cleaned := trimDecorativeEdges(SanitizeDisplayText(rawTrimmed))
	if cleaned == "" {
		// Pure URL/metadata continuation line such as "🔗 https://www.themoviedb.org/movie/99999".
		return extractRawValidationTags(rawTrimmed) != "" || hasAnyURL(rawTrimmed)
	}
	if cardSpecKeyPrefix.MatchString(cleaned) || cardSizeKeyPrefix.MatchString(cleaned) || cardMetaKeyPrefix.MatchString(cleaned) {
		return true
	}
	if isGapMetadataOnly(cleaned) || isCardSpecOrSubItem(cleaned) {
		return true
	}
	if tmdbLabel.MatchString(rawTrimmed) {
		withoutTMDB := tmdbLabel.ReplaceAllString(cleaned, " ")
		if !hasAlphaNumRune(withoutTMDB) {
			return true
		}
	}
	return false
}

func summarizeCardLines(cardLines []string) (displayTitle, rawContext, validationTags string) {
	if len(cardLines) == 0 {
		return "", "", ""
	}
	validationTags = extractRawValidationTags(strings.Join(cardLines, "\n"))

	var titleParts []string
	var rawParts []string
	for _, rawLine := range cardLines {
		rawDecor := trimDecorativeEdges(strings.TrimSpace(rawLine))
		if rawDecor == "" {
			continue
		}
		if cardSkipRawPrefix.MatchString(rawDecor) {
			continue
		}
		if (hasAnyURL(rawDecor) || hasResourceLink(rawDecor)) &&
			keyOnlyLinePattern.MatchString(strings.TrimSpace(stripURLsAndPasscodesForDisplay(rawDecor))) {
			continue
		}
		cleaned := trimDecorativeEdges(SanitizeDisplayText(rawLine))
		if cleaned == "" || isGenericAnchorText(cleaned) {
			continue
		}
		switch {
		case cardSkipRawPrefix.MatchString(cleaned):
			// Exclude plot/synopsis/source lines from technical RawText and displayTitle.
			continue
		case cardRemarkPrefix.MatchString(rawDecor), cardRemarkPrefix.MatchString(cleaned):
			// Keep only non-negated technical content from remark/note lines, never cluttering displayTitle.
			val := trimDecorativeEdges(SanitizeDisplayText(cardRemarkPrefix.ReplaceAllString(rawDecor, "")))
			val = trimDecorativeEdges(StripNegatedTechSpecs(val))
			if val != "" && !isGenericAnchorText(val) {
				rawParts = append(rawParts, val)
			}
			continue
		case cardTitleKeyPrefix.MatchString(rawDecor), cardTitleKeyPrefix.MatchString(cleaned):
			valSource := cleaned
			if cardTitleKeyPrefix.MatchString(rawDecor) {
				valSource = SanitizeDisplayText(cardTitleKeyPrefix.ReplaceAllString(rawDecor, ""))
			} else {
				valSource = cardTitleKeyPrefix.ReplaceAllString(cleaned, "")
			}
			if val := trimDecorativeEdges(valSource); val != "" && !isGenericAnchorText(val) {
				titleParts = append(titleParts, val)
				rawParts = append(rawParts, StripNegatedTechSpecs(val))
			}
		case cardSpecKeyPrefix.MatchString(rawDecor), cardSpecKeyPrefix.MatchString(cleaned):
			valSource := cleaned
			if cardSpecKeyPrefix.MatchString(rawDecor) {
				valSource = SanitizeDisplayText(cardSpecKeyPrefix.ReplaceAllString(rawDecor, ""))
			} else {
				valSource = cardSpecKeyPrefix.ReplaceAllString(cleaned, "")
			}
			if val := trimDecorativeEdges(valSource); val != "" && !isGenericAnchorText(val) {
				titleParts = append(titleParts, val)
				rawParts = append(rawParts, StripNegatedTechSpecs(val))
			}
		case cardSizeKeyPrefix.MatchString(rawDecor), cardSizeKeyPrefix.MatchString(cleaned),
			cardMetaKeyPrefix.MatchString(rawDecor), cardMetaKeyPrefix.MatchString(cleaned):
			// Size and auxiliary metadata stay in rawParts for SizeText/TMDB/tag extraction
			// without cluttering the display title. If the field value after prefix was purely
			// a stripped URL (e.g. "链接：https://..."), skip the bare key label.
			if cardMetaKeyPrefix.MatchString(rawDecor) {
				afterKey := trimDecorativeEdges(SanitizeDisplayText(cardMetaKeyPrefix.ReplaceAllString(rawDecor, "")))
				if afterKey == "" {
					continue
				}
			}
			if sanitizedTech := trimDecorativeEdges(StripNegatedTechSpecs(cleaned)); sanitizedTech != "" {
				rawParts = append(rawParts, sanitizedTech)
			}
		default:
			cleanedNoInlineSynopsis := trimDecorativeEdges(inlineSynopsisTail.ReplaceAllString(cleaned, " "))
			if cleanedNoInlineSynopsis != "" {
				titleParts = append(titleParts, cleanedNoInlineSynopsis)
			}
			if sanitizedTech := trimDecorativeEdges(StripNegatedTechSpecs(cleaned)); sanitizedTech != "" {
				rawParts = append(rawParts, sanitizedTech)
			}
		}
	}

	for _, part := range titleParts {
		displayTitle = mergeED2KBlockHeading(displayTitle, part)
	}
	rawContext = buildMultilineContextText(rawParts...)
	if displayTitle == "" && len(cardLines) == 1 {
		rawDecor := trimDecorativeEdges(strings.TrimSpace(cardLines[0]))
		cleaned := trimDecorativeEdges(SanitizeDisplayText(cardLines[0]))
		if !cardSkipRawPrefix.MatchString(rawDecor) && !cardRemarkPrefix.MatchString(rawDecor) &&
			!cardMetaKeyPrefix.MatchString(rawDecor) && !cardSkipRawPrefix.MatchString(cleaned) &&
			!cardRemarkPrefix.MatchString(cleaned) && !cardMetaKeyPrefix.MatchString(cleaned) {
			displayTitle = strings.ReplaceAll(rawContext, "\n", " ")
		}
	}
	return displayTitle, rawContext, validationTags
}

func collectValidPasscodes(s string, firstOnly bool) []string {
	s = normalizeHorizontalSpace(s)
	if s == "" {
		return nil
	}
	schemeSpans := knownURLSchemePrefixRe.FindAllStringIndex(s, -1)
	var codes []string
	offset := 0
	for offset < len(s) {
		rel := passcode.FindStringSubmatchIndex(s[offset:])
		if rel == nil {
			break
		}
		loc := [4]int{offset + rel[0], offset + rel[1], offset + rel[2], offset + rel[3]}
		rawStart, rawEnd := expandPasscodeMatchBounds(s, loc[:], false)
		if isRejectedPasscodeExtractMatch(s, loc[:], offset, rawStart, rawEnd, schemeSpans) {
			offset = advancePasscodeOffsetOneRune(s, loc[0])
			continue
		}
		code := s[loc[2]:loc[3]]
		if publicSharePasscode.MatchString(code) {
			codes = append(codes, code)
			if firstOnly {
				return codes
			}
			nextOff := max(rawEnd, loc[1])
			if nextOff <= offset {
				nextOff = advancePasscodeOffsetOneRune(s, loc[0])
			}
			offset = nextOff
			continue
		}
		offset = advancePasscodeOffsetOneRune(s, loc[0])
	}
	return codes
}

// extractPasscode strips all URLs first so query params inside non-115 URLs
// (such as https://example.com/a'b?pwd=ab12 or https://example.com/片（2024）?pwd=ab12)
// are never mistaken for 115 passcodes, and rejects URL scheme tokens via collectValidPasscodes.
func extractPasscode(text string) string {
	noURLs := stripAllURLs(normalizeHorizontalSpace(text))
	if codes := collectValidPasscodes(noURLs, true); len(codes) > 0 {
		return codes[0]
	}
	return ""
}

func isPasscodeOnlyLine(line string) bool {
	trimmed := strings.TrimSpace(normalizeHorizontalSpace(line))
	if trimmed == "" || hasResourceLink(trimmed) || hasAnyURL(trimmed) || len(collectValidPasscodes(trimmed, true)) == 0 {
		return false
	}
	rest := stripPasscodeSnippets(trimmed)
	return strings.TrimFunc(rest, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}) == ""
}

func matchingCloseBracket(open rune) (rune, bool) {
	switch open {
	case '(':
		return ')', true
	case '（':
		return '）', true
	case '[':
		return ']', true
	case '【':
		return '】', true
	default:
		return 0, false
	}
}

func matchingOpenBracket(close rune) (rune, bool) {
	switch close {
	case ')':
		return '(', true
	case '）':
		return '（', true
	case ']':
		return '[', true
	case '】':
		return '【', true
	default:
		return 0, false
	}
}

func hasUnclosedOpenBracket(s string, open, close rune) bool {
	depth := 0
	for _, r := range s {
		if r == open {
			depth++
		} else if r == close && depth > 0 {
			depth--
		}
	}
	return depth > 0
}

// consumeFirstPasscode extracts at most one valid non-URL passcode from gap and removes
// that passcode segment (including balanced inner/outer brackets) from gap.
func consumeFirstPasscode(gap string) (code string, before string, after string, ok bool) {
	gap = normalizeHorizontalSpace(gap)
	urlSpans := collectBalancedURLSpans(gap)
	overlapsURL := func(s, e int) bool {
		for _, sp := range urlSpans {
			if sp[1] > s && sp[0] < e {
				return true
			}
		}
		return false
	}
	schemeSpans := knownURLSchemePrefixRe.FindAllStringIndex(gap, -1)
	offset := 0
	for offset < len(gap) {
		rel := passcode.FindStringSubmatchIndex(gap[offset:])
		if rel == nil {
			break
		}
		loc := [4]int{offset + rel[0], offset + rel[1], offset + rel[2], offset + rel[3]}
		if loc[2] < 0 || loc[3] < loc[2] || overlapsURL(loc[0], loc[1]) {
			offset = advancePasscodeOffsetOneRune(gap, loc[0])
			continue
		}
		start, end := expandPasscodeMatchBounds(gap, loc[:], false)
		if isRejectedPasscodeExtractMatch(gap, loc[:], offset, start, end, schemeSpans) {
			offset = advancePasscodeOffsetOneRune(gap, loc[0])
			continue
		}
		candidate := gap[loc[2]:loc[3]]
		if !publicSharePasscode.MatchString(candidate) {
			offset = advancePasscodeOffsetOneRune(gap, loc[0])
			continue
		}
		leftTrim := strings.TrimRightFunc(gap[:start], unicode.IsSpace)
		rightTrim := strings.TrimLeftFunc(gap[end:], unicode.IsSpace)
		var consumedMatchingCloseFor rune
		if len(leftTrim) > 0 && len(rightTrim) > 0 {
			openRune, openSize := utf8.DecodeLastRuneInString(leftTrim)
			closeRune, closeSize := utf8.DecodeRuneInString(rightTrim)
			if wantClose, isOpen := matchingCloseBracket(openRune); isOpen && closeRune == wantClose {
				start = len(leftTrim) - openSize
				end = len(gap) - len(rightTrim) + closeSize
			} else if wantOpen, isClose := matchingOpenBracket(closeRune); isClose && hasUnclosedOpenBracket(gap[:start], wantOpen, closeRune) {
				end = len(gap) - len(rightTrim) + closeSize
				consumedMatchingCloseFor = wantOpen
			}
		}
		leftPart := strings.TrimSpace(strings.TrimRight(gap[:start], " ,，;；|-/:："))
		if consumedMatchingCloseFor != 0 && strings.HasPrefix(leftPart, string(consumedMatchingCloseFor)) {
			leftPart = strings.TrimSpace(strings.TrimLeft(leftPart[utf8.RuneLen(consumedMatchingCloseFor):], " ,，;；|-/:："))
		}
		rightPart := strings.TrimSpace(strings.TrimLeft(gap[end:], " ,，;；|-/:："))
		return candidate, leftPart, rightPart, true
	}
	return "", gap, "", false
}

// consumeLeadingGapLeftMeta peels leading file-size fields (such as "大小：12GB",
// "体积: 12.5GB", "12GB", "(12.5GB)") from the head of a passcode-free multi-link gap
// so left link[k] retains its trailing size without polluting right link[k+1]'s title.
func consumeLeadingGapLeftMeta(gap string) (leftMeta string, rest string) {
	pos := 0
	for pos < len(gap) {
		loc := leadingGapSizeToken.FindStringIndex(gap[pos:])
		if loc == nil || loc[0] != 0 || loc[1] <= 0 {
			break
		}
		pos += loc[1]
	}
	if pos == 0 {
		return "", gap
	}
	left := strings.TrimSpace(strings.Trim(gap[:pos], " ,，;；|-/:："))
	right := strings.TrimSpace(strings.TrimLeft(gap[pos:], " ,，;；|-/:："))
	return left, right
}

// mergeED2KBlockHeading merges a tightly adjacent standalone heading with the
// first ED2K link's inline prefix label, stripping passcodes from both and
// deduplicating repeated tokens while preserving original token order.
func mergeED2KBlockHeading(standaloneHeading, inlinePrefix string) string {
	h1 := CleanDisplayTitle(standaloneHeading)
	h2 := CleanDisplayTitle(inlinePrefix)
	if h1 == "" {
		return h2
	}
	if h2 == "" || strings.EqualFold(h1, h2) {
		return h1
	}
	seen := make(map[string]bool)
	for _, tok := range strings.Fields(h1) {
		seen[strings.ToLower(tok)] = true
	}
	var extra []string
	for _, tok := range strings.Fields(h2) {
		key := strings.ToLower(tok)
		if seen[key] {
			continue
		}
		seen[key] = true
		extra = append(extra, tok)
	}
	if len(extra) == 0 {
		return h1
	}
	sep := " "
	if endsInOpenNegation(h1) {
		sep = " | "
	}
	return h1 + sep + strings.Join(extra, " ")
}

func hasAlphaNumRune(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsNumber(r)
	}) >= 0
}

func isASCIIAlphaNumByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func stripASCIIBounded(s string, re *regexp.Regexp) string {
	var b strings.Builder
	copied := 0
	pos := 0
	for pos < len(s) {
		loc := re.FindStringIndex(s[pos:])
		if loc == nil {
			break
		}
		start := pos + loc[0]
		end := pos + loc[1]
		if end <= start {
			pos = start + 1
			continue
		}
		leftOK := start == 0 || !isASCIIAlphaNumByte(s[start-1])
		rightOK := end == len(s) || !isASCIIAlphaNumByte(s[end])
		if leftOK && !rightOK {
			for end2 := end - 1; end2 > start; end2-- {
				if !isASCIIAlphaNumByte(s[end2]) {
					if sub := re.FindStringIndex(s[start:end2]); sub != nil && sub[0] == 0 && sub[1] == end2-start {
						end = end2
						rightOK = true
						break
					}
				}
			}
		}
		if leftOK && rightOK {
			b.WriteString(s[copied:start])
			b.WriteByte(' ')
			copied = end
			pos = end
		} else {
			pos = start + 1
		}
	}
	if copied == 0 {
		return s
	}
	b.WriteString(s[copied:])
	return b.String()
}

func stripMixedBounded(s string, re *regexp.Regexp) string {
	var b strings.Builder
	copied := 0
	pos := 0
	for pos < len(s) {
		loc := re.FindStringIndex(s[pos:])
		if loc == nil {
			break
		}
		start := pos + loc[0]
		end := pos + loc[1]
		if end <= start {
			pos = start + 1
			continue
		}
		leftOK := !isASCIIAlphaNumByte(s[start]) || start == 0 || !isASCIIAlphaNumByte(s[start-1])
		rightOK := !isASCIIAlphaNumByte(s[end-1]) || end == len(s) || !isASCIIAlphaNumByte(s[end])
		if leftOK && !rightOK {
			for end2 := end - 1; end2 > start; end2-- {
				if !isASCIIAlphaNumByte(s[end2-1]) || !isASCIIAlphaNumByte(s[end2]) {
					if sub := re.FindStringIndex(s[start:end2]); sub != nil && sub[0] == 0 && sub[1] == end2-start {
						end = end2
						rightOK = true
						break
					}
				}
			}
		}
		if leftOK && rightOK {
			b.WriteString(s[copied:start])
			b.WriteByte(' ')
			copied = end
			pos = end
		} else {
			pos = start + 1
		}
	}
	if copied == 0 {
		return s
	}
	b.WriteString(s[copied:])
	return b.String()
}

func extractAllPasscodes(text string) []string {
	noURLs := stripAllURLs(normalizeHorizontalSpace(text))
	return collectValidPasscodes(noURLs, false)
}

func hasHanRune(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool {
		return unicode.Is(unicode.Han, r)
	}) >= 0
}

// isGapMetadataOnly reports whether text preceding a passcode in the gap between
// link[i] and link[i+1] contains only whitespace, punctuation, file sizes (including
// prefixed fields such as 大小：12GB / 体积: 12.5GB / 容量：... / 尺寸：... / Size: ...),
// or pure quality/spec annotations (meaning the passcode segment belongs to link[i])
// rather than a substantive new title heading for link[i+1].
func isGapMetadataOnly(before string) bool {
	trimmed := strings.TrimSpace(normalizeHorizontalSpace(before))
	if trimmed == "" {
		return true
	}
	if hasMovieMarker(trimmed) || hasTVMarker(trimmed) || tmdbLabel.MatchString(trimmed) {
		return false
	}
	stripped := stripSharedSpecTokens(trimmed, false, false)
	return !hasAlphaNumRune(stripped)
}

func stripPrefixedGapSizes(s string) string {
	var b strings.Builder
	copied := 0
	pos := 0
	for pos < len(s) {
		loc := gapPrefixedSize.FindStringIndex(s[pos:])
		if loc == nil {
			break
		}
		start := pos + loc[0]
		end := pos + loc[1]
		if end <= start {
			pos = start + 1
			continue
		}
		leftOK := !isASCIIAlphaNumByte(s[start]) || start == 0 || !isASCIIAlphaNumByte(s[start-1])
		rightOK := end == len(s) || !isASCIIAlphaNumByte(s[end])
		if leftOK && rightOK {
			b.WriteString(s[copied:start])
			b.WriteByte(' ')
			copied = end
			pos = end
		} else {
			pos = start + 1
		}
	}
	if copied == 0 {
		return s
	}
	b.WriteString(s[copied:])
	return b.String()
}

// isNewED2KBlockHeading reports whether an inline prefix on an ED2K line inside
// an active ED2K block introduces a new resource block heading (explicit title,
// media-type tag like [电影]/[剧集]/类型：电影, or TMDB tag) rather than a sub-item/episode/spec continuation.
func isNewED2KBlockHeading(inlineLabel string) bool {
	trimmed := strings.TrimSpace(normalizeHorizontalSpace(inlineLabel))
	if trimmed == "" {
		return false
	}
	if hasMovieMarker(trimmed) || hasTVMarker(trimmed) || tmdbLabel.MatchString(trimmed) {
		return true
	}
	stripped := stripSharedSpecTokens(trimmed, true, false)
	stripped = stripASCIIBounded(stripped, ed2kIndexTokenASCII)
	return hasAlphaNumRune(stripped)
}

func is115Link(link string) bool {
	trimmed := trimBalancedURL(strings.TrimSpace(normalizeHorizontalSpace(link)), 0)
	lower := strings.ToLower(trimmed)
	return !strings.HasPrefix(lower, "ed2k://") && !strings.HasPrefix(lower, "magnet:") && shareResourcePattern.MatchString(trimmed)
}

func isFullTVQuery(q resources.Query) bool {
	return q.MediaType == "tv" && !q.SeasonSpecified && q.Season == 0 && len(q.Episodes) == 0
}

type parsedED2K struct {
	candidate Candidate
	sizeBytes uint64
	hash      string
}

func hasASCIIPrefixFold(s, lowerASCIIPrefix string) bool {
	if len(s) < len(lowerASCIIPrefix) {
		return false
	}
	for i := 0; i < len(lowerASCIIPrefix); i++ {
		b := s[i]
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		if b != lowerASCIIPrefix[i] {
			return false
		}
	}
	return true
}

func toUpperASCII(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}

func toLowerASCII(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}

func isASCIIHex32(s string) bool {
	if len(s) != 32 {
		return false
	}
	for i := 0; i < 32; i++ {
		b := s[i]
		if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')) {
			return false
		}
	}
	return true
}

func isASCIIBase32_32(s string) bool {
	if len(s) != 32 {
		return false
	}
	for i := 0; i < 32; i++ {
		b := s[i]
		if !((b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '2' && b <= '7')) {
			return false
		}
	}
	return true
}

func isValidED2KPartHashList(val string) bool {
	if val == "" {
		return false
	}
	for _, chunk := range strings.Split(val, ":") {
		if !isASCIIHex32(chunk) {
			return false
		}
	}
	return true
}

func isValidED2KPort(port string) bool {
	if len(port) == 0 || len(port) > 5 || port[0] == '0' {
		return false
	}
	n := 0
	for i := 0; i < len(port); i++ {
		b := port[i]
		if b < '0' || b > '9' {
			return false
		}
		n = n*10 + int(b-'0')
	}
	return n >= 1 && n <= 65535
}

func isValidED2KHostname(host string) bool {
	if len(host) == 0 || len(host) > 253 || strings.Contains(host, ":") {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		if !isASCIIAlphaNumByte(label[0]) || !isASCIIAlphaNumByte(label[len(label)-1]) {
			return false
		}
		for i := 0; i < len(label); i++ {
			b := label[i]
			if !isASCIIAlphaNumByte(b) && b != '-' {
				return false
			}
		}
	}
	last := labels[len(labels)-1]
	for i := 0; i < len(last); i++ {
		b := last[i]
		if (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') {
			return true
		}
	}
	return false
}

func isValidED2KHostOrIP(host string) bool {
	if host == "" || strings.Contains(host, "%") {
		return false
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.IsValid() && addr.Zone() == ""
	}
	return isValidED2KHostname(host)
}

func isValidED2KWebSeedURL(raw string) bool {
	if raw == "" || (!hasASCIIPrefixFold(raw, "http://") && !hasASCIIPrefixFold(raw, "https://")) {
		return false
	}
	for _, r := range raw {
		if r <= 0x20 || r == 0x7f || unicode.IsSpace(r) || unicode.Is(unicode.C, r) || isZeroWidthRune(r) || strings.ContainsRune("|<>\"`\\", r) {
			return false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Opaque != "" || u.Host == "" {
		return false
	}
	if strings.HasPrefix(u.Host, "[") {
		if strings.HasSuffix(u.Host, "]") {
			inner := u.Host[1 : len(u.Host)-1]
			addr, ipErr := netip.ParseAddr(inner)
			if ipErr != nil || !addr.IsValid() || !addr.Is6() || addr.Zone() != "" {
				return false
			}
		} else {
			h, p, splitErr := net.SplitHostPort(u.Host)
			if splitErr != nil || !isValidED2KPort(p) {
				return false
			}
			addr, ipErr := netip.ParseAddr(h)
			if ipErr != nil || !addr.IsValid() || !addr.Is6() || addr.Zone() != "" {
				return false
			}
		}
	} else if strings.Contains(u.Host, ":") {
		h, p, splitErr := net.SplitHostPort(u.Host)
		if splitErr != nil || !isValidED2KHostOrIP(h) || !isValidED2KPort(p) {
			return false
		}
	} else if !isValidED2KHostOrIP(u.Host) {
		return false
	}
	return strings.HasPrefix(u.Path, "/") && strings.Trim(u.Path, "/") != ""
}

func isValidED2KSourcesList(list string) bool {
	if list == "" {
		return false
	}
	for _, r := range list {
		if r <= 0x20 || r == 0x7f || unicode.IsSpace(r) || unicode.Is(unicode.C, r) || isZeroWidthRune(r) {
			return false
		}
	}
	items := strings.Split(list, ",")
	if len(items) == 0 {
		return false
	}
	for _, item := range items {
		if item == "" {
			return false
		}
		h, p, err := net.SplitHostPort(item)
		if err != nil || !isValidED2KHostOrIP(h) || !isValidED2KPort(p) {
			return false
		}
	}
	return true
}

func parseED2KLink(link string) (name string, size uint64, normalizedURL string, md4Hex string, ok bool) {
	if !hasASCIIPrefixFold(link, "ed2k://|file|") || !strings.HasSuffix(link, "|/") {
		return "", 0, "", "", false
	}
	fields := strings.Split(link, "|")
	if len(fields) < 6 || fields[len(fields)-1] != "/" || !isASCIIHex32(fields[4]) {
		return "", 0, "", "", false
	}
	parsedSize, err := strconv.ParseUint(fields[3], 10, 64)
	parsedName, nameErr := url.PathUnescape(fields[2])
	if err != nil || nameErr != nil || parsedSize == 0 || parsedSize > 1<<63-1 || len(parsedName) > 1024 || !utf8.ValidString(parsedName) ||
		strings.Trim(parsedName, " ") != parsedName || parsedName == "" || parsedName == "." || parsedName == ".." ||
		strings.ContainsAny(parsedName, "/\\|%:\"<>\x60") || strings.IndexFunc(parsedName, func(r rune) bool {
		return unicode.Is(unicode.C, r) || (r != ' ' && unicode.IsSpace(r))
	}) >= 0 {
		return "", 0, "", "", false
	}

	var extBuilder strings.Builder
	seenH := ""
	seenP := ""
	extraFields := fields[5 : len(fields)-1]
	for idx := 0; idx < len(extraFields); idx++ {
		ext := extraFields[idx]
		switch {
		case hasASCIIPrefixFold(ext, "h="):
			val := ext[2:]
			if !isASCIIBase32_32(val) {
				return "", 0, "", "", false
			}
			up := toUpperASCII(val)
			if seenH != "" && seenH != up {
				return "", 0, "", "", false
			}
			if seenH == "" {
				seenH = up
				extBuilder.WriteString("|h=")
				extBuilder.WriteString(up)
			}
		case hasASCIIPrefixFold(ext, "p="):
			val := ext[2:]
			if !isValidED2KPartHashList(val) {
				return "", 0, "", "", false
			}
			up := toUpperASCII(val)
			if seenP != "" && seenP != up {
				return "", 0, "", "", false
			}
			if seenP == "" {
				seenP = up
				extBuilder.WriteString("|p=")
				extBuilder.WriteString(up)
			}
		case hasASCIIPrefixFold(ext, "s="):
			val := ext[2:]
			if !isValidED2KWebSeedURL(val) {
				return "", 0, "", "", false
			}
			extBuilder.WriteString("|s=")
			extBuilder.WriteString(val)
		case hasASCIIPrefixFold(ext, "sources,"):
			val := ext[len("sources,"):]
			if !isValidED2KSourcesList(val) {
				return "", 0, "", "", false
			}
			extBuilder.WriteString("|sources,")
			extBuilder.WriteString(val)
		case ext == "/" && idx+1 == len(extraFields)-1 && hasASCIIPrefixFold(extraFields[idx+1], "sources,"):
			val := extraFields[idx+1][len("sources,"):]
			if !isValidED2KSourcesList(val) {
				return "", 0, "", "", false
			}
			extBuilder.WriteString("|/|sources,")
			extBuilder.WriteString(val)
			idx++
		default:
			return "", 0, "", "", false
		}
	}

	normalizedName := strings.ReplaceAll(url.QueryEscape(parsedName), "+", "%20")
	md4 := toLowerASCII(fields[4])
	return parsedName, parsedSize, fmt.Sprintf("ed2k://|file|%s|%d|%s%s|/", normalizedName, parsedSize, toUpperASCII(fields[4]), extBuilder.String()), md4, true
}

func formatBytesSize(size uint64) string {
	switch {
	case size >= 1<<40:
		return fmt.Sprintf("%.2f TB", float64(size)/(1<<40))
	case size >= 1<<30:
		return fmt.Sprintf("%.2f GB", float64(size)/(1<<30))
	case size >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(size)/(1<<20))
	default:
		return fmt.Sprintf("%.2f GB", float64(size)/(1<<30))
	}
}

func buildMultilineContextText(parts ...string) string {
	out := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return strings.Join(out, "\n")
}

func buildContextText(parts ...string) string {
	out := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return strings.Join(out, " ")
}

type anchoredEntitySpan struct {
	absStart  int
	absEnd    int
	url       string
	label     string
	startLine int
	endLine   int
}

type lineLink struct {
	lineStart    int
	lineEnd      int
	absOffset    int
	isEntity     bool
	entityID     int
	isMultiStart bool
	isMultiEnd   bool
	url          string
	label        string
}

func Parse(m Message, q resources.Query, allowPack bool, magnet ...bool) []Candidate {
	type located struct {
		candidate Candidate
		offset    int
	}
	m = normalizeMessageInput(m)
	q.Title = normalizeHorizontalSpace(q.Title)
	fullTV := isFullTVQuery(q)
	enableMagnet := len(magnet) > 0 && magnet[0]

	lines := strings.Split(m.Text, "\n")
	lineStarts := make([]int, len(lines))
	lineEnds := make([]int, len(lines))
	pos := 0
	for i, line := range lines {
		lineStarts[i] = pos
		lineEnds[i] = pos + len(line)
		pos += len(line) + 1
	}
	lineIndexAt := func(off int) int {
		if off < 0 || off > len(m.Text) {
			return -1
		}
		for i := range lines {
			if off >= lineStarts[i] && off <= lineEnds[i] {
				return i
			}
		}
		return -1
	}
	consumedPasscodeLines := make([]bool, len(lines))

	var found []located
	buildCandidate := func(blockTitle, blockRaw, label, link, extra, explicitPass, validationExtra string) (Candidate, uint64, string, bool) {
		blockTitle = strings.TrimSpace(blockTitle)
		blockRaw = strings.TrimSpace(blockRaw)
		label = strings.TrimSpace(label)
		extra = strings.TrimSpace(extra)
		link = strings.TrimSpace(link)
		if hasASCIIPrefixFold(link, "ed2k://") {
			if mED2K := ed2kSpanScanPattern.FindString(link); mED2K != "" && mED2K == trimBalancedURL(link, 0) {
				link = mED2K
			}
		} else {
			link = trimBalancedURL(link, 0)
		}
		c := Candidate{}
		var ed2kBytes uint64
		var ed2kHash string
		var ed2kRawName string
		var magnetDN string
		lowerLink := strings.ToLower(link)

		cleanBlockTitle := SanitizeDisplayText(blockTitle)
		cleanBlockRaw := SanitizeMultilineText(blockRaw)
		cleanLabel := trimDecorativeEdges(SanitizeDisplayText(label))
		cleanExtra := SanitizeDisplayText(extra)
		labelIsGeneric := cleanLabel == "" || isGenericAnchorText(cleanLabel)

		if strings.HasPrefix(lowerLink, "ed2k://") {
			name, size, normURL, hash, ok := parseED2KLink(link)
			if !ok {
				return Candidate{}, 0, "", false
			}
			c.Title, c.Kind, c.URL = name, "ed2k", normURL
			c.Size = fmt.Sprintf("%.2f GB", float64(size)/(1<<30))
			ed2kBytes, ed2kHash, ed2kRawName = size, hash, name
		} else if strings.HasPrefix(lowerLink, "magnet:") {
			if !enableMagnet || magnetHash(link) == "" {
				return Candidate{}, 0, "", false
			}
			c.Kind, c.URL = "magnet", link
			magnetDN = extractMagnetDN(link)
			if !labelIsGeneric && cleanBlockTitle != "" && !isGenericAnchorText(cleanBlockTitle) {
				c.Title = mergeED2KBlockHeading(cleanBlockTitle, cleanLabel)
			} else if !labelIsGeneric {
				c.Title = cleanLabel
			} else if cleanBlockTitle != "" && !isGenericAnchorText(cleanBlockTitle) {
				c.Title = cleanBlockTitle
			}
			if c.Title == "" {
				c.Title = SanitizeDisplayText(magnetDN)
			}
			if c.Title == "" && cleanExtra != "" && !isGenericAnchorText(cleanExtra) {
				c.Title = cleanExtra
			}
		} else {
			if !strings.Contains(link, "://") {
				link = "https://" + link
			}
			_, code, password := ParsePublicShareURL(link)
			if code == "" {
				return Candidate{}, 0, "", false
			}
			u, _ := url.Parse(link)
			c.Kind, c.URL, c.Password = "115", "https://"+strings.TrimPrefix(strings.ToLower(u.Host), "www.")+"/s/"+code, password
			if c.Password == "" && explicitPass != "" && publicSharePasscode.MatchString(explicitPass) {
				c.Password = explicitPass
			}
			if !labelIsGeneric && cleanBlockTitle != "" && !isGenericAnchorText(cleanBlockTitle) {
				c.Title = mergeED2KBlockHeading(cleanBlockTitle, cleanLabel)
			} else if !labelIsGeneric {
				c.Title = cleanLabel
			} else if cleanBlockTitle != "" && !isGenericAnchorText(cleanBlockTitle) {
				c.Title = cleanBlockTitle
			}
			if c.Title == "" && cleanExtra != "" && !isGenericAnchorText(cleanExtra) {
				c.Title = cleanExtra
			}
		}

		// Strip URLs and passcodes BEFORE media-type, TMDB, quality/size classification and RawText capture.
		// Always retain the decoded ED2K filename alongside any card body context for ED2K validation.
		cleanDN := SanitizeDisplayText(magnetDN)
		cleanED2KName := SanitizeDisplayText(ed2kRawName)
		titleForContext := SanitizeDisplayText(c.Title)

		var contextText string
		if !labelIsGeneric {
			if cleanBlockRaw != "" {
				contextText = buildMultilineContextText(cleanBlockRaw, cleanLabel, titleForContext, cleanED2KName, cleanDN, cleanExtra)
			} else {
				contextText = buildMultilineContextText(cleanBlockTitle, cleanLabel, titleForContext, cleanED2KName, cleanDN, cleanExtra)
			}
		} else {
			if cleanBlockRaw != "" {
				contextText = buildMultilineContextText(cleanBlockRaw, cleanED2KName, cleanDN, cleanExtra)
			} else {
				contextText = buildMultilineContextText(cleanBlockTitle, titleForContext, cleanED2KName, cleanDN, cleanExtra)
			}
			if contextText == "" {
				contextText = buildMultilineContextText(cleanLabel)
			}
		}
		c.RawText = contextText
		validationText := buildContextText(
			contextText,
			validationExtra,
			extractRawValidationTags(label),
			extractRawValidationTags(extra),
			extractRawValidationTags(magnetDN),
			extractRawValidationTags(ed2kRawName),
		)
		if !matchesTitle(validationText, q) {
			return Candidate{}, 0, "", false
		}
		if !matchScope(&c, validationText, q, allowPack) || (!fullTV && c.Kind != "115" && q.MediaType == "tv" && len(c.Episodes) == 0) {
			return Candidate{}, 0, "", false
		}
		var techFields []string
		for _, rawField := range []string{blockRaw, blockTitle, func() string {
			if !labelIsGeneric {
				return cleanLabel
			}
			return ""
		}(), cleanED2KName, cleanDN, cleanExtra} {
			if strippedField := StripNegatedTechSpecs(rawField); strippedField != "" {
				techFields = append(techFields, strippedField)
			}
		}
		if len(techFields) == 0 {
			if strippedTitle := StripNegatedTechSpecs(titleForContext); strippedTitle != "" {
				techFields = append(techFields, strippedTitle)
			}
		}
		techContext := strings.Join(techFields, "\n")
		c.Quality = qualityLabel.FindString(techContext)
		if c.Size == "" {
			c.Size = sizeLabel.FindString(techContext)
		}
		// Finalize display fields AFTER all ED2K filename / magnet dn URL decoding and scope/TMDB validation
		// so aiying.Parse itself never returns any passcode or URL residual in Candidate.Title or Candidate.RawText.
		c.Title = SanitizeDisplayText(c.Title)
		c.RawText = SanitizeMultilineText(c.RawText)
		c.Size = SanitizeDisplayText(c.Size)
		return c, ed2kBytes, ed2kHash, true
	}

	add := func(blockTitle, blockRaw, label, link, extra, explicitPass, validationExtra string, offset int) {
		if c, _, _, ok := buildCandidate(blockTitle, blockRaw, label, link, extra, explicitPass, validationExtra); ok {
			found = append(found, located{c, offset})
		}
	}

	// 1. Separate anchored TextURL entities from out-of-band unanchored entities.
	var rawAnchored []anchoredEntitySpan
	var unanchoredEntities []Entity
	for _, e := range m.Entities {
		if e.Label == "" || e.Label == e.URL {
			continue
		}
		start := e.Offset
		end := start + len(e.Label)
		if start >= 0 && end >= start && end <= len(m.Text) && m.Text[start:end] == e.Label {
			sl := lineIndexAt(start)
			el := lineIndexAt(end)
			if sl >= 0 && el >= sl {
				rawAnchored = append(rawAnchored, anchoredEntitySpan{
					absStart: start, absEnd: end, url: e.URL, label: e.Label, startLine: sl, endLine: el,
				})
				continue
			}
		}
		unanchoredEntities = append(unanchoredEntities, e)
	}

	slices.SortStableFunc(rawAnchored, func(a, b anchoredEntitySpan) int {
		if a.absStart != b.absStart {
			return a.absStart - b.absStart
		}
		return (b.absEnd - b.absStart) - (a.absEnd - a.absStart)
	})
	var anchored []anchoredEntitySpan
	for _, ae := range rawAnchored {
		if len(anchored) > 0 && ae.absStart < anchored[len(anchored)-1].absEnd {
			continue
		}
		anchored = append(anchored, ae)
	}

	bodyHas115Link := false
	for _, e := range unanchoredEntities {
		pass := ""
		if is115Link(e.URL) {
			bodyHas115Link = true
			pass = extractPasscode(e.Label)
		}
		add("", "", SanitizeDisplayText(e.Label), e.URL, "", pass, extractRawValidationTags(e.Label), e.Offset)
	}

	// 2. Build unified, strictly sorted, non-overlapping lineLinks[i] combining TextURL entities and plain URLs.
	lineLinks := make([][]lineLink, len(lines))
	coveredByMultiEntity := make([]bool, len(lines))
	for id, ae := range anchored {
		if ae.startLine == ae.endLine {
			sl := ae.startLine
			lineLinks[sl] = append(lineLinks[sl], lineLink{
				lineStart: ae.absStart - lineStarts[sl],
				lineEnd:   ae.absEnd - lineStarts[sl],
				absOffset: ae.absStart,
				isEntity:  true,
				entityID:  id,
				url:       ae.url,
				label:     ae.label,
			})
		} else {
			sl, el := ae.startLine, ae.endLine
			lineLinks[sl] = append(lineLinks[sl], lineLink{
				lineStart:    ae.absStart - lineStarts[sl],
				lineEnd:      len(lines[sl]),
				absOffset:    ae.absStart,
				isEntity:     true,
				entityID:     id,
				isMultiStart: true,
				url:          ae.url,
				label:        ae.label,
			})
			for ml := sl + 1; ml < el; ml++ {
				coveredByMultiEntity[ml] = true
			}
			lineLinks[el] = append(lineLinks[el], lineLink{
				lineStart:  0,
				lineEnd:    ae.absEnd - lineStarts[el],
				absOffset:  ae.absStart,
				isEntity:   true,
				entityID:   id,
				isMultiEnd: true,
				url:        ae.url,
				label:      ae.label,
			})
		}
	}

	overlapsAnchored := func(absStart, absEnd int) bool {
		for _, ae := range anchored {
			if ae.absEnd <= absStart {
				continue
			}
			if ae.absStart >= absEnd {
				break
			}
			return true
		}
		return false
	}

	for i, line := range lines {
		if coveredByMultiEntity[i] {
			continue
		}
		for _, sp := range findURLSpans(line, true) {
			absStart := lineStarts[i] + sp.start
			absEnd := lineStarts[i] + sp.end
			if overlapsAnchored(absStart, absEnd) {
				continue
			}
			lineLinks[i] = append(lineLinks[i], lineLink{
				lineStart: sp.start,
				lineEnd:   sp.end,
				absOffset: absStart,
				isEntity:  false,
				url:       sp.url,
			})
		}
		if len(lineLinks[i]) > 1 {
			slices.SortStableFunc(lineLinks[i], func(a, b lineLink) int {
				if a.lineStart != b.lineStart {
					return a.lineStart - b.lineStart
				}
				if a.isEntity != b.isEntity {
					if a.isEntity {
						return -1
					}
					return 1
				}
				return (b.lineEnd - b.lineStart) - (a.lineEnd - a.lineStart)
			})
			dedup := lineLinks[i][:0]
			for _, lk := range lineLinks[i] {
				if len(dedup) > 0 && lk.lineStart < dedup[len(dedup)-1].lineEnd {
					continue
				}
				dedup = append(dedup, lk)
			}
			lineLinks[i] = dedup
		}
	}

	var ed2kGroup []parsedED2K
	var ed2kHeading string
	var ed2kOffset int
	ed2kBlockActive := false
	ed2kBlockHeading := ""
	ed2kBlockRaw := ""
	ed2kBlockTMDB := ""
	var cardLines []string
	var lastCardLines []string
	cardConsumed := false
	cardHasWorkTitle := false
	cardSawNumbered := false
	sawBlankInCard := false
	pendingHeadingPasscode := ""
	bodyHasAnyLinks := len(unanchoredEntities) > 0
	bodyBlockCount := len(unanchoredEntities)
	unlinkedBodyBlockCount := 0
	var singleBlockFallbackLines []string
	type multiEntityCtx struct {
		title string
		raw   string
		tmdb  string
	}
	multiEntityPrefix := make(map[int]multiEntityCtx)

	resetCard := func() {
		cardLines = nil
		cardConsumed = false
		cardHasWorkTitle = false
		cardSawNumbered = false
		sawBlankInCard = false
		pendingHeadingPasscode = ""
	}

	flushED2KGroup := func() {
		if len(ed2kGroup) == 0 {
			return
		}
		defer func() {
			ed2kGroup = nil
			ed2kHeading = ""
			ed2kOffset = 0
		}()
		if len(ed2kGroup) == 1 {
			found = append(found, located{ed2kGroup[0].candidate, ed2kOffset})
			return
		}
		urls := make([]string, 0, len(ed2kGroup))
		sanitizedNames := make([]string, 0, len(ed2kGroup))
		seenHash := map[string]bool{}
		var totalBytes uint64
		var allEpisodes []int
		commonSeason := 0
		seasonMixed := false
		quality := ""
		for _, item := range ed2kGroup {
			if item.hash != "" && seenHash[item.hash] {
				continue
			}
			if item.hash != "" {
				seenHash[item.hash] = true
			}
			urls = append(urls, item.candidate.URL)
			sanitizedNames = append(sanitizedNames, SanitizeDisplayText(item.candidate.Title))
			totalBytes += item.sizeBytes
			allEpisodes = append(allEpisodes, item.candidate.Episodes...)
			if item.candidate.Season > 0 {
				if commonSeason == 0 {
					commonSeason = item.candidate.Season
				} else if commonSeason != item.candidate.Season {
					seasonMixed = true
				}
			}
			if quality == "" && item.candidate.Quality != "" {
				quality = item.candidate.Quality
			}
		}
		if len(urls) == 1 {
			found = append(found, located{ed2kGroup[0].candidate, ed2kOffset})
			return
		}
		slices.Sort(allEpisodes)
		allEpisodes = slices.Compact(allEpisodes)
		if seasonMixed {
			commonSeason = 0
		}
		title := SanitizeDisplayText(ed2kHeading)
		if title == "" || hasResourceLink(title) {
			baseFirst := SanitizeDisplayText(ed2kGroup[0].candidate.Title)
			title = fmt.Sprintf("%s 等 %d 个文件", baseFirst, len(urls))
		} else {
			title = fmt.Sprintf("%s (%d 个文件)", title, len(urls))
		}
		merged := Candidate{
			Title:    title,
			URL:      strings.Join(urls, "\n"),
			Kind:     "ed2k",
			Quality:  quality,
			Size:     formatBytesSize(totalBytes),
			Season:   commonSeason,
			Episodes: allEpisodes,
			RawText:  strings.TrimSpace(SanitizeDisplayText(ed2kHeading) + "\n" + strings.Join(sanitizedNames, "\n")),
		}
		if commonSeason > 0 {
			merged.Scope = fmt.Sprintf("S%02d", commonSeason)
			if len(allEpisodes) == 0 {
				merged.Scope += " 全季"
			} else {
				for _, ep := range allEpisodes {
					merged.Scope += fmt.Sprintf(" E%02d", ep)
				}
			}
		}
		found = append(found, located{merged, ed2kOffset})
	}

	resetED2KBlock := func() {
		flushED2KGroup()
		ed2kBlockActive = false
		ed2kBlockHeading = ""
		ed2kBlockRaw = ""
		ed2kBlockTMDB = ""
	}

	// 3. Process lines sequentially with exclusive neighbor-to-neighbor gap segmentation.
	for i, line := range lines {
		links := lineLinks[i]
		if len(links) == 0 {
			resetED2KBlock()
			if coveredByMultiEntity[i] {
				continue
			}
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				if cardConsumed {
					resetCard()
				} else if len(cardLines) > 0 {
					sawBlankInCard = true
				}
				continue
			}
			if consumedPasscodeLines[i] {
				resetCard()
				continue
			}
			if isPasscodeOnlyLine(trimmed) {
				if !cardConsumed && len(cardLines) > 0 {
					if pass := extractPasscode(trimmed); pass != "" {
						pendingHeadingPasscode = pass
					}
				} else {
					resetCard()
				}
				continue
			}
			if isCardBoilerplateLine(trimmed) {
				continue
			}
			cleanedTrimmed := trimDecorativeEdges(SanitizeDisplayText(trimmed))
			if cardConsumed {
				resetCard()
			} else if len(cardLines) > 0 {
				startsNewWork := false
				if sawBlankInCard && !isCardContinuationLine(trimmed) {
					startsNewWork = true
				} else if hasLeadingItemNumber(trimmed) && (cardSawNumbered || cardHasWorkTitle) {
					startsNewWork = true
				} else if (cardTitleKeyPrefix.MatchString(cleanedTrimmed) || hasLeadingTitleKey(trimmed)) && cardHasWorkTitle {
					startsNewWork = true
				}
				if startsNewWork {
					unlinkedBodyBlockCount++
					resetCard()
				}
			}
			sawBlankInCard = false
			if hasLeadingItemNumber(trimmed) {
				cardSawNumbered = true
			}
			if (!isCardContinuationLine(trimmed) && !isCardSpecOrSubItem(trimmed)) || cardTitleKeyPrefix.MatchString(cleanedTrimmed) || hasLeadingTitleKey(trimmed) {
				cardHasWorkTitle = true
			}
			if pass := extractPasscode(trimmed); pass != "" {
				pendingHeadingPasscode = pass
			}
			cardLines = append(cardLines, trimmed)
			continue
		}
		bodyHasAnyLinks = true
		for _, lk := range links {
			if is115Link(lk.url) {
				bodyHas115Link = true
			}
		}

		lineHasOnlyED2K := true
		for _, lk := range links {
			if lk.isEntity || !strings.HasPrefix(strings.ToLower(lk.url), "ed2k://") {
				lineHasOnlyED2K = false
				break
			}
		}
		if !lineHasOnlyED2K {
			resetED2KBlock()
		}

		n := len(links)
		rawLocalPrefixes := make([]string, n)
		localPrefixes := make([]string, n)
		rawLinkExtras := make([]string, n)
		linkExtras := make([]string, n)
		linkPasses := make([]string, n)

		linkOwnURLOrLabelPass := func(lk lineLink) string {
			if !is115Link(lk.url) {
				return ""
			}
			raw := lk.url
			if !strings.Contains(raw, "://") {
				raw = "https://" + raw
			}
			if _, _, urlPass := ParsePublicShareURL(raw); urlPass != "" {
				return urlPass
			}
			if lk.isEntity {
				return extractPasscode(lk.label)
			}
			return ""
		}

		pre0 := line[:links[0].lineStart]
		if !links[0].isMultiStart && is115Link(links[0].url) {
			linkPasses[0] = linkOwnURLOrLabelPass(links[0])
			if linkPasses[0] == "" {
				linkPasses[0] = extractPasscode(pre0)
			}
		}
		rawLocalPrefixes[0] = pre0
		localPrefixes[0] = SanitizeDisplayText(pre0)

		for k := 0; k < n; k++ {
			gapEnd := len(line)
			if k+1 < n {
				gapEnd = links[k+1].lineStart
			}
			gap := line[links[k].lineEnd:gapEnd]

			if k+1 < n {
				// Decouple gap ownership from overwriting left link[k]'s existing passcode:
				// whenever beforeCode is empty or pure size/quality/spec metadata for 115 link[k],
				// consume beforeCode + that passcode segment for link[k] (preserving any existing
				// passcode on link[k]) and pass only the remainder after that passcode to link[k+1].
				afterForRight := gap
				consumedPassForLeft := false
				if !links[k].isMultiStart && is115Link(links[k].url) {
					if code, before, after, ok := consumeFirstPasscode(gap); ok && isGapMetadataOnly(before) {
						if linkPasses[k] == "" {
							linkPasses[k] = code
						}
						rawLinkExtras[k] = before
						linkExtras[k] = SanitizeDisplayText(before)
						afterForRight = after
						consumedPassForLeft = true
					}
				}
				if !consumedPassForLeft && !links[k].isMultiStart {
					if leftMeta, rest := consumeLeadingGapLeftMeta(afterForRight); leftMeta != "" {
						rawLinkExtras[k] = leftMeta
						linkExtras[k] = SanitizeDisplayText(leftMeta)
						afterForRight = rest
					}
				}

				if !links[k+1].isMultiStart && is115Link(links[k+1].url) {
					linkPasses[k+1] = linkOwnURLOrLabelPass(links[k+1])
					if linkPasses[k+1] == "" {
						linkPasses[k+1] = extractPasscode(afterForRight)
					}
				}
				rawLocalPrefixes[k+1] = afterForRight
				localPrefixes[k+1] = SanitizeDisplayText(afterForRight)
			} else if !links[k].isMultiStart {
				if is115Link(links[k].url) && linkPasses[k] == "" {
					if code, before, after, ok := consumeFirstPasscode(gap); ok {
						linkPasses[k] = code
						rawLinkExtras[k] = before + " " + after
						linkExtras[k] = SanitizeDisplayText(before + " " + after)
					} else {
						rawLinkExtras[k] = gap
						linkExtras[k] = SanitizeDisplayText(gap)
					}
				} else {
					rawLinkExtras[k] = gap
					linkExtras[k] = SanitizeDisplayText(gap)
				}
			}
		}

		// Next-line passcode-only consumption applies exclusively to the final link on line i.
		lastIdx := n - 1
		if !links[lastIdx].isMultiStart && is115Link(links[lastIdx].url) &&
			i+1 < len(lines) && !consumedPasscodeLines[i+1] && isPasscodeOnlyLine(lines[i+1]) {
			if linkPasses[lastIdx] == "" {
				linkPasses[lastIdx] = extractPasscode(lines[i+1])
			}
			consumedPasscodeLines[i+1] = true
		}

		if lineHasOnlyED2K {
			if len(cardLines) > 0 {
				firstInline := trimDecorativeEdges(localPrefixes[0])
				firstSubstantive := firstInline != "" && !isGenericAnchorText(firstInline)
				firstIsSpec := firstSubstantive && isCardSpecOrSubItem(rawLocalPrefixes[0])
				if firstSubstantive && !firstIsSpec && (cardConsumed || sawBlankInCard) {
					if !cardConsumed {
						unlinkedBodyBlockCount++
					}
					resetCard()
				}
			}
			cardTitle, cardRaw, cardValidation := summarizeCardLines(cardLines)
			for k, lk := range links {
				rawInline := rawLocalPrefixes[k]
				inlineLabel := localPrefixes[k]
				rawExtra := rawLinkExtras[k]
				extra := linkExtras[k]
				inlineValid := extractRawValidationTags(rawInline)
				extraValid := extractRawValidationTags(rawExtra)
				ownED2KValid := buildContextText(inlineValid, extraValid)
				ownED2KHasTMDB := tmdbLabel.MatchString(ownED2KValid)
				if !ed2kBlockActive {
					// Merge tightly adjacent standalone card heading with the first ED2K link's
					// inline prefix label BEFORE filtering so all subsequent bare ED2K lines inherit both.
					ed2kBlockActive = true
					if ownED2KHasTMDB && hasConflictingTMDBOrMedia(cardValidation, ownED2KValid) {
						ed2kBlockHeading = SanitizeDisplayText(inlineLabel)
						ed2kBlockRaw = ed2kBlockHeading
						ed2kBlockTMDB = inlineValid
					} else {
						ed2kBlockHeading = mergeED2KBlockHeading(cardTitle, inlineLabel)
						ed2kBlockRaw = buildContextText(cardRaw, inlineLabel)
						if ownED2KHasTMDB {
							ed2kBlockTMDB = buildContextText(extractMediaOnlyTags(cardValidation), inlineValid)
						} else {
							ed2kBlockTMDB = buildContextText(cardValidation, inlineValid)
						}
					}
					if len(cardLines) > 0 {
						lastCardLines = append([]string(nil), cardLines...)
					} else if inlineLabel != "" {
						singleBlockFallbackLines = append(singleBlockFallbackLines, inlineLabel)
					}
					bodyBlockCount++
					resetCard()
				} else if isNewED2KBlockHeading(inlineLabel) || inlineValid != "" {
					// Already in an ED2K block, but this link carries an explicit new inline heading,
					// media-type tag, or TMDB identifier: close the previous group and switch the
					// active block heading BEFORE filtering so subsequent bare lines inherit the new block.
					flushED2KGroup()
					ed2kBlockHeading = SanitizeDisplayText(inlineLabel)
					ed2kBlockRaw = ed2kBlockHeading
					ed2kBlockTMDB = inlineValid
					bodyBlockCount++
					resetCard()
				}
				effLabel := inlineLabel
				if effLabel == "" {
					effLabel = ed2kBlockHeading
				}
				candValid := buildContextText(ed2kBlockTMDB, extraValid)
				if tmdbLabel.MatchString(extraValid) && !tmdbLabel.MatchString(inlineValid) {
					candValid = buildContextText(extractMediaOnlyTags(ed2kBlockTMDB), extraValid)
				}
				if c, sz, hash, ok := buildCandidate(ed2kBlockHeading, ed2kBlockRaw, effLabel, lk.url, extra, "", candValid); ok {
					if len(ed2kGroup) == 0 {
						ed2kHeading = ed2kBlockHeading
						ed2kOffset = lk.absOffset
					}
					ed2kGroup = append(ed2kGroup, parsedED2K{candidate: c, sizeBytes: sz, hash: hash})
				}
			}
			continue
		}

		cardTitle, cardRaw, cardValidation := summarizeCardLines(cardLines)
		hasCardContext := func() bool {
			return cardTitle != "" || cardRaw != "" || cardValidation != ""
		}
		reloadCardSummary := func() {
			cardTitle, cardRaw, cardValidation = summarizeCardLines(cardLines)
		}

		lineResetCardAfter := false
		lineSwitchedWork := false
		activeLineValidation := ""
		sameLineHeading := ""
		sameLineRaw := ""

		advanceLineValidation := func(k int, ownValid string, ownHasTMDB bool, ownHasMedia bool, ownHasNewTitle bool) string {
			startsNewCtx := ownHasTMDB || ownHasMedia || ownHasNewTitle
			if startsNewCtx {
				if k > 0 {
					sameLineHeading = ""
					sameLineRaw = ""
					lineSwitchedWork = true
					if hasCardContext() {
						if !cardConsumed {
							unlinkedBodyBlockCount++
						}
						resetCard()
						reloadCardSummary()
					}
					activeLineValidation = ownValid
					return activeLineValidation
				}
				// k == 0: check whether link[0] breaks from an existing pre-line card or continues it.
				if hasCardContext() && ((ownHasNewTitle && (cardConsumed || sawBlankInCard || cardHasWorkTitle)) ||
					((ownHasTMDB || ownHasMedia) && (cardConsumed || hasConflictingTMDBOrMedia(cardValidation, ownValid)))) {
					if !cardConsumed {
						unlinkedBodyBlockCount++
					}
					resetCard()
					reloadCardSummary()
					activeLineValidation = ownValid
					return activeLineValidation
				}
				if hasCardContext() {
					if ownHasTMDB {
						activeLineValidation = buildContextText(extractMediaOnlyTags(cardValidation), ownValid)
					} else {
						activeLineValidation = buildContextText(cardValidation, ownValid)
					}
					return activeLineValidation
				}
				activeLineValidation = ownValid
				return activeLineValidation
			}

			// Bare link or pure-spec continuation (no new TMDB ID, no new explicit media type, no new title):
			// inherit activeLineValidation until a new work appears on the line!
			if activeLineValidation != "" {
				return buildContextText(activeLineValidation, ownValid)
			}
			if !lineSwitchedWork && hasCardContext() {
				activeLineValidation = buildContextText(cardValidation, ownValid)
				return activeLineValidation
			}
			return ownValid
		}

		for k, lk := range links {
			rawInline := rawLocalPrefixes[k]
			inlineLabel := trimDecorativeEdges(localPrefixes[k])
			inlineValid := extractRawValidationTags(rawInline)
			inlineSubstantive := inlineLabel != "" && !isGenericAnchorText(inlineLabel)
			inlineIsSpec := inlineSubstantive && isCardSpecOrSubItem(rawInline) && inlineValid == ""
			rawExtra := rawLinkExtras[k]
			extra := linkExtras[k]
			extraValid := extractRawValidationTags(rawExtra)
			pass := linkPasses[k]

			if lk.isMultiStart {
				ownStartHasTMDB := tmdbLabel.MatchString(inlineValid)
				ownStartHasMedia := hasMovieMarker(inlineValid) || hasTVMarker(inlineValid)
				ownStartNewTitle := inlineSubstantive && !inlineIsSpec
				startValid := advanceLineValidation(k, inlineValid, ownStartHasTMDB, ownStartHasMedia, ownStartNewTitle)
				if ownStartNewTitle {
					mergedTitle := mergeED2KBlockHeading(cardTitle, inlineLabel)
					mergedRaw := buildContextText(cardRaw, inlineLabel)
					if hasCardContext() && !cardConsumed {
						lastCardLines = append([]string(nil), cardLines...)
					}
					bodyBlockCount++
					lineResetCardAfter = true
					multiEntityPrefix[lk.entityID] = multiEntityCtx{
						title: mergedTitle,
						raw:   mergedRaw,
						tmdb:  startValid,
					}
				} else if hasCardContext() && !lineSwitchedWork {
					mergedTitle := mergeED2KBlockHeading(cardTitle, func() string {
						if inlineIsSpec {
							return inlineLabel
						}
						return ""
					}())
					multiEntityPrefix[lk.entityID] = multiEntityCtx{
						title: mergedTitle,
						raw:   buildContextText(cardRaw, inlineLabel),
						tmdb:  startValid,
					}
					if !cardConsumed {
						bodyBlockCount++
						lastCardLines = append([]string(nil), cardLines...)
						cardConsumed = true
					}
				} else if inlineSubstantive || inlineValid != "" {
					bodyBlockCount++
					multiEntityPrefix[lk.entityID] = multiEntityCtx{
						title: inlineLabel,
						raw:   inlineLabel,
						tmdb:  startValid,
					}
				} else if sameLineHeading != "" || startValid != "" {
					multiEntityPrefix[lk.entityID] = multiEntityCtx{
						title: sameLineHeading,
						raw:   sameLineRaw,
						tmdb:  startValid,
					}
				}
				pendingHeadingPasscode = ""
				continue
			}

			if lk.isEntity {
				cleanEntityLabel := trimDecorativeEdges(SanitizeDisplayText(lk.label))
				entityValid := extractRawValidationTags(lk.label)
				entitySubstantive := cleanEntityLabel != "" && !isGenericAnchorText(cleanEntityLabel)
				entityIsSpec := entitySubstantive && isCardSpecOrSubItem(lk.label) && entityValid == ""

				var blockTitle, blockRaw, finalValid string
				if lk.isMultiEnd {
					ctx := multiEntityPrefix[lk.entityID]
					tailValid := buildContextText(inlineValid, entityValid, extraValid)
					ownEndValid := buildContextText(ctx.tmdb, tailValid)
					if tmdbLabel.MatchString(tailValid) && tmdbLabel.MatchString(ctx.tmdb) &&
						hasConflictingTMDBOrMedia(ctx.tmdb, tailValid) {
						ownEndValid = tailValid
					}
					blockTitle, blockRaw, finalValid = ctx.title, ctx.raw, ownEndValid
					if ownEndValid != "" {
						activeLineValidation = ownEndValid
					}
				} else {
					ownEntityValid := buildContextText(inlineValid, entityValid, extraValid)
					ownHasTMDB := tmdbLabel.MatchString(ownEntityValid)
					ownHasMedia := hasMovieMarker(ownEntityValid) || hasTVMarker(ownEntityValid)
					ownHasNewTitle := (inlineSubstantive && !inlineIsSpec) || (!inlineSubstantive && entitySubstantive && !entityIsSpec)
					finalValid = advanceLineValidation(k, ownEntityValid, ownHasTMDB, ownHasMedia, ownHasNewTitle)

					if hasCardContext() && !lineSwitchedWork {
						blockTitle = cardTitle
						if inlineIsSpec {
							blockTitle = mergeED2KBlockHeading(cardTitle, cleanSpecSuffixForTitle(inlineLabel))
						} else if inlineSubstantive {
							blockTitle = mergeED2KBlockHeading(cardTitle, inlineLabel)
						}
						blockRaw = buildContextText(cardRaw, func() string {
							if inlineSubstantive {
								return inlineLabel
							}
							return ""
						}())
						if !cardConsumed {
							bodyBlockCount++
							lastCardLines = append([]string(nil), cardLines...)
							cardConsumed = true
						}
					} else if inlineSubstantive && !inlineIsSpec {
						blockTitle = inlineLabel
						blockRaw = inlineLabel
						bodyBlockCount++
						lineResetCardAfter = true
					} else if inlineIsSpec && sameLineHeading != "" {
						blockTitle = mergeED2KBlockHeading(sameLineHeading, inlineLabel)
						blockRaw = buildContextText(sameLineRaw, inlineLabel)
					} else if !inlineSubstantive && (!entitySubstantive || entityIsSpec) && sameLineHeading != "" {
						blockTitle = sameLineHeading
						blockRaw = sameLineRaw
					} else {
						if inlineSubstantive {
							blockTitle = inlineLabel
							blockRaw = inlineLabel
						}
						if inlineSubstantive || entitySubstantive || inlineValid != "" || entityValid != "" {
							bodyBlockCount++
							lineResetCardAfter = true
						}
					}
				}

				if pass == "" && is115Link(lk.url) && (!inlineSubstantive || inlineIsSpec) && pendingHeadingPasscode != "" && !lineSwitchedWork {
					pass = pendingHeadingPasscode
					pendingHeadingPasscode = ""
				} else {
					pendingHeadingPasscode = ""
				}
				if inlineSubstantive || entitySubstantive {
					combined := mergeED2KBlockHeading(blockTitle, func() string {
						if entitySubstantive {
							return cleanEntityLabel
						}
						return ""
					}())
					if combined != "" {
						sameLineHeading = combined
						sameLineRaw = buildContextText(blockRaw, cleanEntityLabel)
						singleBlockFallbackLines = append(singleBlockFallbackLines, combined)
					}
				}
				add(blockTitle, blockRaw, cleanEntityLabel, lk.url, extra, pass, finalValid, lk.absOffset)
				continue
			}

			// Plain resource link (115, magnet, or mixed-line ED2K): inherit activeLineValidation
			// for bare/spec links on the same line, and reset when a new TMDB ID, media type, or work title appears.
			ownPlainValid := buildContextText(inlineValid, extraValid)
			ownHasTMDB := tmdbLabel.MatchString(ownPlainValid)
			ownHasMedia := hasMovieMarker(ownPlainValid) || hasTVMarker(ownPlainValid)
			ownHasNewTitle := inlineSubstantive && !inlineIsSpec
			finalValid := advanceLineValidation(k, ownPlainValid, ownHasTMDB, ownHasMedia, ownHasNewTitle)

			label := ""
			blockTitle := ""
			blockRaw := ""
			if !inlineSubstantive || inlineIsSpec {
				if hasCardContext() && !lineSwitchedWork {
					blockTitle = cardTitle
					if inlineIsSpec {
						label = mergeED2KBlockHeading(cardTitle, cleanSpecSuffixForTitle(inlineLabel))
						blockTitle = label
					} else {
						label = cardTitle
					}
					blockRaw = buildContextText(cardRaw, func() string {
						if inlineIsSpec {
							return inlineLabel
						}
						return ""
					}())
					if !cardConsumed {
						bodyBlockCount++
						lastCardLines = append([]string(nil), cardLines...)
						cardConsumed = true
					}
				} else if sameLineHeading != "" {
					if inlineIsSpec {
						label = mergeED2KBlockHeading(sameLineHeading, inlineLabel)
					} else {
						label = sameLineHeading
					}
					blockTitle = label
					blockRaw = buildContextText(sameLineRaw, func() string {
						if inlineIsSpec {
							return inlineLabel
						}
						return ""
					}())
				} else if inlineIsSpec {
					label = inlineLabel
					blockTitle = inlineLabel
					blockRaw = inlineLabel
					bodyBlockCount++
				} else if inlineValid != "" || extraValid != "" {
					bodyBlockCount++
				}
				if pass == "" && is115Link(lk.url) && pendingHeadingPasscode != "" && !lineSwitchedWork {
					pass = pendingHeadingPasscode
					pendingHeadingPasscode = ""
				} else {
					pendingHeadingPasscode = ""
				}
			} else {
				label = inlineLabel
				if hasCardContext() && !cardConsumed && !lineSwitchedWork {
					blockTitle = mergeED2KBlockHeading(cardTitle, label)
					label = blockTitle
					blockRaw = buildContextText(cardRaw, inlineLabel)
					lastCardLines = append([]string(nil), cardLines...)
					cardConsumed = true
				} else if strings.HasPrefix(strings.ToLower(lk.url), "ed2k://") && cardTitle != "" && !lineSwitchedWork {
					blockTitle = mergeED2KBlockHeading(cardTitle, label)
					blockRaw = buildContextText(cardRaw, label)
				}
				bodyBlockCount++
				pendingHeadingPasscode = ""
				sameLineHeading = label
				sameLineRaw = buildContextText(blockRaw, label)
				singleBlockFallbackLines = append(singleBlockFallbackLines, label)
				lineResetCardAfter = true
			}
			add(blockTitle, blockRaw, label, lk.url, extra, pass, finalValid, lk.absOffset)
		}
		if lineResetCardAfter {
			resetCard()
		}
	}
	flushED2KGroup()
	if len(cardLines) > 0 && !cardConsumed {
		unlinkedBodyBlockCount++
	}

	// 4. Process Telegram inline keyboard URL buttons (KeyboardButtonURL) with strict single-card isolation.
	numResourceButtons := 0
	num115Buttons := 0
	for _, b := range m.Buttons {
		if b.URL != "" && hasResourceLink(b.URL) {
			numResourceButtons++
			if is115Link(b.URL) {
				num115Buttons++
			}
		}
	}
	if numResourceButtons > 0 {
		bodyPasscodes := extractAllPasscodes(m.Text)
		distinctBodyTMDBs := countDistinctTMDBIDs(m.Text)
		conflictingBodyMedia := hasMovieMarker(m.Text) && hasTVMarker(m.Text)

		var btnLines []string
		isSingleCard := false
		isMultiBlockBody := distinctBodyTMDBs > 1 || conflictingBodyMedia || len(bodyPasscodes) > 1

		if !bodyHasAnyLinks {
			// All resource links live in reply_markup URL buttons: verify whether m.Text is
			// a single unambiguous work card rather than a multi-work listing.
			var curLines []string
			curHasTitle := false
			curHasHan := false
			curSawNumbered := false
			mediaTagLines := 0
			sawBlank := false
			multiWork := isMultiBlockBody

			for _, rawLine := range lines {
				trimmed := strings.TrimSpace(rawLine)
				if trimmed == "" {
					if len(curLines) > 0 {
						sawBlank = true
					}
					continue
				}
				if isCardBoilerplateLine(trimmed) || isPasscodeOnlyLine(trimmed) {
					continue
				}
				cleaned := trimDecorativeEdges(SanitizeDisplayText(trimmed))
				cont := isCardContinuationLine(trimmed)
				specOnly := isCardSpecOrSubItem(trimmed)
				numbered := hasLeadingItemNumber(trimmed)
				explicitTitleKey := cardTitleKeyPrefix.MatchString(cleaned) || hasLeadingTitleKey(trimmed)
				lineHasMediaTag := movieBracketLabel.MatchString(trimmed) || tvBracketLabel.MatchString(trimmed)
				if lineHasMediaTag {
					mediaTagLines++
					if mediaTagLines > 1 {
						multiWork = true
					}
				}
				lineHasHan := hasHanRune(cleaned)

				if len(curLines) > 0 {
					if sawBlank && !cont {
						multiWork = true
					} else if numbered && (curSawNumbered || curHasTitle) {
						multiWork = true
					} else if explicitTitleKey && curHasTitle {
						multiWork = true
					} else if !cont && !specOnly && curHasTitle {
						isBilingualAlias := !sawBlank && !numbered && !explicitTitleKey && mediaTagLines <= 1 &&
							numResourceButtons == 1 && curHasHan != lineHasHan
						if !isBilingualAlias {
							multiWork = true
						}
					}
				}

				sawBlank = false
				if numbered {
					curSawNumbered = true
				}
				if (!cont && !specOnly) || explicitTitleKey {
					curHasTitle = true
					if lineHasHan {
						curHasHan = true
					}
				}
				curLines = append(curLines, trimmed)
			}

			if multiWork {
				isMultiBlockBody = true
			} else if len(curLines) > 0 {
				isSingleCard = true
				btnLines = curLines
			}
		} else {
			totalBodyBlocks := bodyBlockCount + unlinkedBodyBlockCount
			if totalBodyBlocks > 1 {
				isMultiBlockBody = true
			} else if !isMultiBlockBody && totalBodyBlocks == 1 {
				isSingleCard = true
				if len(lastCardLines) > 0 {
					btnLines = lastCardLines
				} else if len(singleBlockFallbackLines) > 0 {
					btnLines = singleBlockFallbackLines
				}
			}
		}

		msgRawValidation := extractRawValidationTags(m.Text)
		var btnCardTitle, btnCardRaw, btnCardValidation string
		if isSingleCard {
			btnCardTitle, btnCardRaw, btnCardValidation = summarizeCardLines(btnLines)
			// Unconditionally attach message-level raw TMDB IDs and explicit media-type markers
			// from uncleaned m.Text (e.g. bare "https://www.themoviedb.org/tv/999 https://115cdn.com/s/...")
			// so buttons never escape raw message-level conflict validation.
			btnCardValidation = buildContextText(btnCardValidation, msgRawValidation)
		}

		var singleCardPasscode string
		if isSingleCard && num115Buttons == 1 && !bodyHas115Link && len(bodyPasscodes) == 1 {
			singleCardPasscode = bodyPasscodes[0]
		}

		bodyPrimaryTitles := make(map[string]bool)
		bodyKeepNumTitles := make(map[string]bool)
		bodyStripNumTitles := make(map[string]bool)
		keepNumOwnerStrip := make(map[string]string)
		baseHasPartVolBlock := make(map[string]bool)
		recordBodySegmentTitle := func(seg string) {
			seg = strings.TrimSpace(seg)
			if seg == "" || isCardBoilerplateLine(seg) || isPasscodeOnlyLine(seg) {
				return
			}
			cleaned := trimDecorativeEdges(SanitizeDisplayText(seg))
			if cleaned == "" {
				return
			}
			isHeading := (!isCardContinuationLine(seg) && !isCardSpecOrSubItem(seg)) || cardTitleKeyPrefix.MatchString(cleaned) || hasLeadingTitleKey(seg)
			if !isHeading {
				return
			}
			kpWith, kpWithout := extractButtonWorkTitleMode(seg, q.MediaType, false, false)
			spWith, spWithout := extractButtonWorkTitleMode(seg, q.MediaType, false, true)
			normKPWith, normKPWithout := normalizeTitleExact(kpWith), normalizeTitleExact(kpWithout)
			normSPWith, normSPWithout := normalizeTitleExact(spWith), normalizeTitleExact(spWithout)
			for _, k := range []string{normKPWith, normKPWithout} {
				if k != "" {
					bodyPrimaryTitles[k] = true
					bodyKeepNumTitles[k] = true
				}
			}
			for _, k := range []string{normSPWith, normSPWithout} {
				if k != "" {
					bodyPrimaryTitles[k] = true
					bodyStripNumTitles[k] = true
				}
			}
			if normKPWithout != "" && normSPWithout != "" {
				keepNumOwnerStrip[normKPWithout] = normSPWithout
			}
			if normKPWith != "" && normSPWith != "" {
				keepNumOwnerStrip[normKPWith] = normSPWith
			}
			if q.MediaType == "tv" {
				for _, stripNums := range []bool{false, true} {
					pWith, pWithout := kpWith, kpWithout
					normPWith, normPWithout := normKPWith, normKPWithout
					if stripNums {
						pWith, pWithout = spWith, spWithout
						normPWith, normPWithout = normSPWith, normSPWithout
					}
					_ = pWith
					_ = pWithout
					bWith, bWithout := extractButtonWorkTitleMode(seg, "tv", true, stripNums)
					normBWith, normBWithout := normalizeTitleExact(bWith), normalizeTitleExact(bWithout)
					if normBWith != "" && normPWith != "" && normPWith != normBWith {
						baseHasPartVolBlock[normBWith] = true
					}
					if normBWithout != "" && normPWithout != "" && normPWithout != normBWithout {
						baseHasPartVolBlock[normBWithout] = true
					}
				}
			}
		}
		if isMultiBlockBody && strings.TrimSpace(q.Title) != "" {
			for _, rawLine := range lines {
				trimmed := strings.TrimSpace(rawLine)
				if trimmed == "" {
					continue
				}
				if resSpans := findURLSpans(trimmed, true); len(resSpans) > 1 {
					prevEnd := 0
					for _, sp := range resSpans {
						if sp.start > prevEnd {
							recordBodySegmentTitle(trimmed[prevEnd:sp.start])
						}
						prevEnd = sp.end
					}
					if prevEnd < len(trimmed) {
						recordBodySegmentTitle(trimmed[prevEnd:])
					}
					continue
				}
				recordBodySegmentTitle(trimmed)
			}
		}

		buttonHasPositiveMultiWorkAttribution := func(btnText string, btnLacksWorkTitle bool) bool {
			if q.MediaType == "movie" && hasTVMarker(btnText) {
				return false
			}
			if q.MediaType == "tv" && hasMovieMarker(btnText) {
				return false
			}
			btnIDs := tmdbLabel.FindAllStringSubmatch(btnText, -1)
			if len(btnIDs) > 0 && q.TMDBID > 0 {
				wantID := strconv.Itoa(q.TMDBID)
				for _, mID := range btnIDs {
					if mID[1] != wantID {
						return false
					}
				}
				return true
			}
			if len(btnIDs) > 1 {
				firstID := btnIDs[0][1]
				for _, mID := range btnIDs[1:] {
					if mID[1] != firstID {
						return false
					}
				}
			}
			if btnLacksWorkTitle {
				return false
			}
			if strings.TrimSpace(q.Title) != "" {
				wantKeep := normalizeTitleExact(stripLeadingTitleDecorationsMode(q.Title, false))
				if wantKeep == "" {
					wantKeep = normalizeTitleExact(q.Title)
				}
				wantStrip := normalizeTitleExact(stripLeadingTitleDecorationsMode(q.Title, true))
				if wantStrip == "" {
					wantStrip = wantKeep
				}
				if wantKeep == "" && wantStrip == "" {
					return false
				}

				// Level 1 (priority): match number-preserving normalized button title first
				// (compatible with both number-preserving and list-number-stripped block titles).
				kpWith, kpWithout := extractButtonWorkTitleMode(btnText, q.MediaType, false, false)
				normKPWith := normalizeTitleExact(kpWith)
				normKPWithout := normalizeTitleExact(kpWithout)
				if (normKPWith != "" && (normKPWith == wantKeep || (wantKeep == wantStrip && normKPWith == wantStrip))) ||
					(normKPWithout != "" && (normKPWithout == wantKeep || (wantKeep == wantStrip && normKPWithout == wantStrip))) {
					return true
				}

				// Do not fall back to stripping a button's leading number if the preserved-number
				// button title already matches another distinct block (or if two blocks distinguish
				// works by that leading number, e.g. "12. 猴子" vs "猴子").
				keepNumConflictsWithTarget := func(normK string) bool {
					if normK == "" {
						return false
					}
					if ownerStrip, ok := keepNumOwnerStrip[normK]; ok {
						if ownerStrip != wantStrip {
							return true
						}
						if normK != ownerStrip && bodyKeepNumTitles[ownerStrip] {
							return true
						}
					}
					return false
				}
				canFallbackStripNum := !keepNumConflictsWithTarget(normKPWithout) && !keepNumConflictsWithTarget(normKPWith) &&
					!(wantKeep != wantStrip && bodyKeepNumTitles[wantStrip] && bodyStripNumTitles[wantStrip])

				// Level 2 (fallback): match list-number-stripped normalized button title.
				spWith, spWithout := extractButtonWorkTitleMode(btnText, q.MediaType, false, true)
				normSPWith := normalizeTitleExact(spWith)
				normSPWithout := normalizeTitleExact(spWithout)
				if canFallbackStripNum && wantStrip != "" {
					if (normSPWith != "" && normSPWith == wantStrip) || (normSPWithout != "" && normSPWithout == wantStrip) {
						return true
					}
				}

				// TV Part/Pt/Vol/Volume fallback (evaluated per base title at Level 1 first, then Level 2).
				if q.MediaType == "tv" {
					matchedKeepBlock := (normKPWith != "" && bodyPrimaryTitles[normKPWith]) || (normKPWithout != "" && bodyPrimaryTitles[normKPWithout])
					if !matchedKeepBlock {
						kfbWith, kfbWithout := extractButtonWorkTitleMode(btnText, "tv", true, false)
						candKWith := normalizeTitleExact(kfbWith)
						candKWithout := normalizeTitleExact(kfbWithout)
						if candKWith != "" && candKWith == wantKeep && !baseHasPartVolBlock[candKWith] && !baseHasPartVolBlock[wantStrip] {
							return true
						}
						if candKWithout != "" && candKWithout == wantKeep && !baseHasPartVolBlock[candKWithout] && !baseHasPartVolBlock[wantStrip] {
							return true
						}
					}
					if canFallbackStripNum && wantStrip != "" {
						matchedStripBlock := (normSPWith != "" && bodyPrimaryTitles[normSPWith]) || (normSPWithout != "" && bodyPrimaryTitles[normSPWithout])
						if !matchedKeepBlock && !matchedStripBlock {
							sfbWith, sfbWithout := extractButtonWorkTitleMode(btnText, "tv", true, true)
							candSWith := normalizeTitleExact(sfbWith)
							candSWithout := normalizeTitleExact(sfbWithout)
							if candSWith != "" && candSWith == wantStrip && !baseHasPartVolBlock[candSWith] {
								return true
							}
							if candSWithout != "" && candSWithout == wantStrip && !baseHasPartVolBlock[candSWithout] {
								return true
							}
						}
					}
				}
				return false
			}
			if q.TMDBID > 0 {
				// Pure TMDB ID search (q.Title == "") over a multi-work / conflicting message:
				// a button without an explicit matching q.TMDBID has no reliable work attribution!
				return false
			}
			return true
		}

		for idx, b := range m.Buttons {
			if b.URL == "" || !hasResourceLink(b.URL) {
				continue
			}
			cleanBtnText := trimDecorativeEdges(SanitizeDisplayText(b.Text))
			btnIsGeneric := cleanBtnText == "" || isGenericAnchorText(cleanBtnText)
			btnLacksWorkTitle := btnIsGeneric || !hasSubstantiveButtonWorkTitle(b.Text)
			if isMultiBlockBody {
				if !buttonHasPositiveMultiWorkAttribution(b.Text, btnLacksWorkTitle) {
					continue
				}
			} else if btnLacksWorkTitle && !isSingleCard && (is115Link(b.URL) || strings.TrimSpace(m.Text) != "") {
				continue
			}

			label := ""
			if !btnIsGeneric {
				if isSingleCard && btnCardTitle != "" {
					label = mergeED2KBlockHeading(btnCardTitle, cleanBtnText)
				} else {
					label = cleanBtnText
				}
			}

			pass := ""
			if is115Link(b.URL) {
				pass = extractPasscode(b.Text)
				if pass == "" && singleCardPasscode != "" {
					pass = singleCardPasscode
				}
			}
			btnValid := buildContextText(btnCardValidation, extractRawValidationTags(b.Text))
			if btnLacksWorkTitle && !isMultiBlockBody {
				btnValid = buildContextText(btnValid, msgRawValidation)
			}
			add(btnCardTitle, btnCardRaw, label, b.URL, "", pass, btnValid, len(m.Text)+idx+1)
		}
	}

	slices.SortStableFunc(found, func(a, b located) int { return a.offset - b.offset })
	out := make([]Candidate, 0, len(found))
	for _, row := range found {
		cand := row.candidate
		cand.Title = SanitizeDisplayText(cand.Title)
		cand.RawText = SanitizeMultilineText(cand.RawText)
		cand.Size = SanitizeDisplayText(cand.Size)
		out = append(out, cand)
	}
	return out
}

func extractMagnetDN(raw string) string {
	if !strings.HasPrefix(strings.ToLower(raw), "magnet:?") {
		return ""
	}
	values, err := url.ParseQuery(raw[len("magnet:?"):])
	if err != nil {
		return ""
	}
	return strings.TrimSpace(values.Get("dn"))
}

func hasResourceLink(text string) bool {
	return len(findURLSpans(normalizeHorizontalSpace(text), true)) > 0
}

// Fingerprint identifies the same resource across deliveries and URL variants.
func (c Candidate) Fingerprint() string {
	switch c.Kind {
	case "115":
		_, code, _ := ParsePublicShareURL(c.URL)
		if code != "" {
			return "115:" + code
		}
	case "ed2k":
		if strings.Contains(c.URL, "\n") {
			var hashes []string
			for _, line := range strings.Split(c.URL, "\n") {
				fields := strings.Split(strings.TrimSpace(line), "|")
				if len(fields) >= 6 {
					hash, err := hex.DecodeString(fields[4])
					if err == nil && len(hash) == 16 {
						hashes = append(hashes, hex.EncodeToString(hash))
					}
				}
			}
			if len(hashes) > 0 {
				slices.Sort(hashes)
				hashes = slices.Compact(hashes)
				sum := sha256.Sum256([]byte(strings.Join(hashes, ",")))
				return "ed2k-batch:" + hex.EncodeToString(sum[:16])
			}
			return ""
		}
		fields := strings.Split(c.URL, "|")
		if len(fields) >= 6 {
			hash, err := hex.DecodeString(fields[4])
			if err == nil && len(hash) == 16 {
				return "ed2k:" + hex.EncodeToString(hash)
			}
		}
	case "magnet":
		if hash := magnetHash(c.URL); hash != "" {
			return "magnet:" + hash
		}
	}
	return ""
}

func magnetHash(raw string) string {
	if !strings.HasPrefix(strings.ToLower(raw), "magnet:?") || strings.ContainsAny(raw, "\r\n#") {
		return ""
	}
	values, err := url.ParseQuery(raw[len("magnet:?"):])
	if err != nil {
		return ""
	}
	var identity string
	for _, xt := range values["xt"] {
		if !strings.HasPrefix(strings.ToLower(xt), "urn:btih:") {
			continue
		}
		value := xt[len("urn:btih:"):]
		var decoded []byte
		if len(value) == 32 {
			decoded, err = base32.StdEncoding.DecodeString(strings.ToUpper(value))
		} else {
			decoded, err = hex.DecodeString(value)
		}
		if err != nil || len(decoded) != 20 {
			return ""
		}
		hash := hex.EncodeToString(decoded)
		if identity != "" && identity != hash {
			return ""
		}
		identity = hash
	}
	return identity
}

// extractButtonWorkTitle strips pure technical specifications (resolution, HDR, frame-rate,
// bit-depth, codec, audio, subtitle, size, edition suffix, button noise, physical disc markers
// Disc/Disk/CD/第<n>碟/第<n>盘, TV season/episode scope, emoji, punctuation).
// In primary normalization (stripTVPartVol == false), movie sequel markers ("Part 2", "Pt. 2",
// "Vol. 2", "第2部", "第二部", Roman numerals) are strictly preserved; when mediaType == "tv"
// and stripTVPartVol == true, TV segment markers ("Part/Pt/Vol/Volume <n>") are also stripped.
func extractButtonWorkTitleMode(raw string, mediaType string, stripTVPartVol bool, stripListNumbers bool) (string, string) {
	raw = normalizeHorizontalSpace(raw)
	cleaned := trimDecorativeEdges(SanitizeDisplayText(stripLeadingTitleDecorationsMode(raw, stripListNumbers)))
	cleaned = trimDecorativeEdges(stripLeadingTitleDecorationsMode(cleaned, stripListNumbers))
	if cleaned == "" || isGenericAnchorText(cleaned) {
		return "", ""
	}
	stripped := cleaned
	stripped = movieBracketLabel.ReplaceAllString(stripped, " ")
	stripped = tvBracketLabel.ReplaceAllString(stripped, " ")
	stripped = movieFieldLabel.ReplaceAllString(stripped, " ")
	stripped = tvFieldLabel.ReplaceAllString(stripped, " ")
	stripped = tmdbLabel.ReplaceAllString(stripped, " ")
	stripped = stripSharedSpecTokens(stripped, false, false)
	stripped = ed2kSubItemCN.ReplaceAllString(stripped, " ")
	stripped = buttonDiscScopeCN.ReplaceAllString(stripped, " ")
	stripped = stripMixedBounded(stripped, buttonTVScopeASCII)
	stripped = stripMixedBounded(stripped, buttonDiscScopeASCII)
	if mediaType == "tv" && stripTVPartVol {
		stripped = stripMixedBounded(stripped, buttonTVPartVolASCII)
	}
	stripped = genericButtonNoise.ReplaceAllString(stripped, " ")
	for {
		next := orphanEditionTokenCN.ReplaceAllString(stripped, " ")
		if next == stripped {
			break
		}
		stripped = next
	}
	stripped = stripLeadingTitleDecorationsMode(stripped, false)
	withYear := trimDecorativeEdges(SanitizeDisplayText(stripped))
	withoutYear := trimDecorativeEdges(SanitizeDisplayText(stripLeadingTitleDecorationsMode(bracketedYearToken.ReplaceAllString(withYear, " "), false)))
	return withYear, withoutYear
}

func extractButtonWorkTitle(raw string, mediaType string, stripTVPartVol bool) (string, string) {
	return extractButtonWorkTitleMode(raw, mediaType, stripTVPartVol, true)
}

func normalizeTitleExact(s string) string {
	mapped := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return unicode.ToLower(r)
		}
		return ' '
	}, normalizeHorizontalSpace(s))
	collapsed := strings.Join(strings.Fields(mapped), " ")
	if collapsed == "" {
		return ""
	}
	if hasHanRune(collapsed) {
		return strings.ReplaceAll(collapsed, " ", "")
	}
	return collapsed
}

func firstMatch(p *regexp.Regexp, text string) string {
	if m := p.FindStringSubmatch(text); len(m) > 1 {
		return m[1]
	}
	return ""
}

func matchesTitle(label string, q resources.Query) bool {
	ids := tmdbLabel.FindAllStringSubmatch(label, -1)
	if q.TMDBID > 0 && len(ids) > 0 {
		for _, id := range ids {
			if id[1] != strconv.Itoa(q.TMDBID) {
				return false
			}
		}
		return true
	}
	if strings.TrimSpace(q.Title) == "" {
		return true
	}
	normalize := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsNumber(r) {
				return unicode.ToLower(r)
			}
			return ' '
		}, s)
	}
	title := strings.Join(strings.Fields(normalize(q.Title)), " ")
	value := strings.Join(strings.Fields(normalize(label)), " ")
	if title == "" {
		return false
	}
	hasHan := strings.IndexFunc(title, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0
	titleNoSpace := strings.ReplaceAll(title, " ", "")
	containsNorm := func(val string) bool {
		if val == "" {
			return false
		}
		if hasHan {
			return strings.Contains(strings.ReplaceAll(val, " ", ""), titleNoSpace)
		}
		return strings.Contains(" "+val+" ", " "+title+" ")
	}
	if containsNorm(value) {
		return true
	}
	withYear, withoutYear := extractButtonWorkTitle(label, q.MediaType, false)
	if containsNorm(strings.Join(strings.Fields(normalize(withYear)), " ")) ||
		containsNorm(strings.Join(strings.Fields(normalize(withoutYear)), " ")) {
		return true
	}
	return false
}

func matchScope(c *Candidate, label string, q resources.Query, allowPack bool) bool {
	fullTV := isFullTVQuery(q)
	season := 0
	explicitSeason := false
	multiSeason := false
	for _, m := range seasonLabel.FindAllStringSubmatch(label, -1) {
		n, _ := strconv.Atoi(m[1] + m[2])
		if n == 0 && m[2] != "" {
			n = chineseSeason(m[2])
		}
		if explicitSeason && n != season {
			if !fullTV {
				return false
			}
			multiSeason = true
			continue
		}
		season, explicitSeason = n, true
	}
	if multiSeason {
		season = 0
		explicitSeason = false
	}
	episodes := []int{}
	episodeText := ongoingLabel.ReplaceAllString(label, " ")
	for _, span := range episodeLabel.FindAllStringIndex(episodeText, -1) {
		if episodeTail.MatchString(episodeText[span[1]:]) {
			if !fullTV {
				return false
			}
			continue
		}
		m := episodeLabel.FindStringSubmatch(episodeText[span[0]:span[1]])
		first, _ := strconv.Atoi(m[1] + m[3])
		last, _ := strconv.Atoi(m[2] + m[4])
		if last == 0 {
			last = first
		}
		if first == 0 || last < first || last-first > 100 {
			if !fullTV {
				return false
			}
			continue
		}
		for ep := first; ep <= last; ep++ {
			episodes = append(episodes, ep)
		}
	}
	if q.MediaType == "movie" {
		return !explicitSeason && !multiSeason && len(episodes) == 0 &&
			!tvLabel.MatchString(label) && !tvSeriesFeature.MatchString(label)
	}
	if q.MediaType == "tv" && movieLabel.MatchString(label) {
		return false
	}
	if fullTV {
		if len(episodes) == 0 {
			c.Through, _ = strconv.Atoi(firstMatch(ongoingLabel, label))
			if c.Through == 0 {
				c.Through, _ = strconv.Atoi(firstMatch(packTotalLabel, label))
			}
		}
		slices.Sort(episodes)
		c.Season, c.Episodes = season, slices.Compact(episodes)
		if explicitSeason {
			c.Scope = fmt.Sprintf("S%02d", season)
			if len(c.Episodes) == 0 {
				c.Scope += " 全季"
			}
			for _, ep := range c.Episodes {
				c.Scope += fmt.Sprintf(" E%02d", ep)
			}
		}
		return true
	}
	pack := packLabel.MatchString(label)
	if !explicitSeason && q.MediaType == "tv" && q.Season == 1 && allowPack && (pack || ongoingLabel.MatchString(label)) {
		season, pack, explicitSeason = 1, true, true
	}
	if (q.SeasonSpecified || q.Season > 0) && season != q.Season {
		return false
	}
	if q.MediaType == "tv" && !explicitSeason {
		return false
	}
	if explicitSeason && len(episodes) == 0 && !pack {
		return false
	}
	if len(episodes) == 0 && explicitSeason && pack {
		c.Through, _ = strconv.Atoi(firstMatch(ongoingLabel, label))
		if c.Through == 0 {
			c.Through, _ = strconv.Atoi(firstMatch(packTotalLabel, label))
		}
	}
	if len(q.Episodes) > 0 {
		if c.Through > 0 && !slices.ContainsFunc(q.Episodes, func(ep int) bool { return ep <= c.Through }) {
			return false
		}
		if len(episodes) == 0 && (!allowPack || !pack) {
			return false
		}
		for _, ep := range episodes {
			if !slices.Contains(q.Episodes, ep) {
				return false
			}
		}
	}
	slices.Sort(episodes)
	c.Season, c.Episodes = season, slices.Compact(episodes)
	if explicitSeason {
		c.Scope = fmt.Sprintf("S%02d", season)
		if len(c.Episodes) == 0 {
			c.Scope += " 全季"
		}
		for _, ep := range c.Episodes {
			c.Scope += fmt.Sprintf(" E%02d", ep)
		}
	}
	return true
}

func chineseSeason(s string) int {
	n := 0
	for _, r := range strings.ReplaceAll(s, "两", "二") {
		if r == '十' {
			n = max(1, n) * 10
			continue
		}
		n += strings.IndexRune("零一二三四五六七八九", r) / 3
	}
	return n
}
