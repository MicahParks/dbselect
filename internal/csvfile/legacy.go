package csvfile

import (
	"bytes"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding"
)

// guessedFrom is how much of a file's start its encoding is guessed from: the lines that hold more than ASCII, up to this
// many bytes.
const guessedFrom = 32 << 10

// The costs of a character, the lower the likelier it is in an encoding's text. A wrong guess changes every letter of
// a file, so they weigh what a language never writes over what it seldom does.
const (
	costLetter  = 5
	costCapital = 3
	costForeign = 16
	costOdd     = 12
	costSymbol  = 8
	costStray   = 20
	costNone    = 28
	costBroken  = 40
)

// startCosts are what an encoding costs before a character is read: how seldom files are in it.
var startCosts = map[Encoding]int{Windows1252: 0, Windows1250: 6, Windows1251: 6, GB18030: 8, ShiftJIS: 8, Big5: 9, EUCKR: 9, EUCJP: 14, UTF8: 12}

// guessed are the encodings a file is guessed to be in, the likeliest first.
var guessed = []Encoding{Windows1252, Windows1250, Windows1251, GB18030, ShiftJIS, Big5, EUCKR, EUCJP, UTF8}

// detectLegacy guesses the encoding of text that states none and is not UTF-8, by how likely its characters are in
// each: by the letters that a language puts in one word, and by the commonest characters of East Asia's.
func detectLegacy(head []byte, whole bool) Encoding {
	if i := bytes.LastIndexAny(head, "\r\n"); !whole && i > 0 {
		// The last line may be cut in a character.
		head = head[:i]
	}
	var sample []byte
	for line := range bytes.FieldsFuncSeq(head, func(r rune) bool { return r == '\n' || r == '\r' }) {
		if len(sample) >= guessedFrom {
			break
		}
		if !ascii(line) {
			sample = append(append(sample, line[:min(len(line), guessedFrom)]...), '\n')
		}
	}
	best, least := Windows1252, math.MaxInt
	for _, e := range guessed {
		cost := startCosts[e]
		switch c := codecs[e]; {
		case c.multi != nil:
			cost += costOfPairs(sample, e)
		case c.single != nil:
			cost += costOfWords(sample, e)
		default:
			cost += costOfUTF8(sample)
		}
		if cost < least {
			best, least = e, cost
		}
	}
	return best
}

// costOfUTF8 is of text that is UTF-8 but for a few bytes.
func costOfUTF8(text []byte) int {
	cost := 0
	for len(text) > 0 {
		r, size := utf8.DecodeRune(text)
		switch {
		case r == utf8.RuneError && size == 1:
			cost += costStray
		case size > 1:
			cost += costLetter + size
		}
		text = text[size:]
	}
	return cost
}

func asciiLetter(c rune) bool { return 'a' <= c|0x20 && c|0x20 <= 'z' }

// costOfWords is of text in an encoding of a byte a character, by its words that are not all ASCII.
func costOfWords(text []byte, e Encoding) int {
	cost := 0
	for word := range bytes.FieldsFuncSeq(asLatin1(text), func(r rune) bool { return r < utf8.RuneSelf && !asciiLetter(r) && r != '\'' }) {
		if ascii(word) {
			continue
		}
		var raw, runes []rune
		for _, r := range string(word) {
			raw, runes = append(raw, r), append(runes, codecs[e].single.DecodeByte(byte(r)))
		}
		if e == Windows1250 {
			// Many letters are the same byte in both, and tell nothing.
			west := make([]rune, len(raw))
			for i, r := range raw {
				west[i] = codecs[Windows1252].single.DecodeByte(byte(r))
			}
			if string(west) == string(runes) {
				cost += costOfWord(west, Windows1252)
				continue
			}
		}
		cost += costOfWord(runes, e)
	}
	return cost
}

// asLatin1 is each byte as the character of its number, so that text in no known encoding splits into words.
func asLatin1(text []byte) []byte {
	out := make([]byte, 0, len(text)+len(text)/4)
	for _, c := range text {
		out = utf8.AppendRune(out, rune(c))
	}
	return out
}

func costOfWord(word []rune, e Encoding) int {
	cost, run, plain, letters := 0, 0, 0, 0
	var foreign [16]int
	languages := alphabets[e]
	for i, r := range word {
		var before, after rune
		if i > 0 {
			before = word[i-1]
		}
		if i+1 < len(word) {
			after = word[i+1]
		}
		if r < utf8.RuneSelf {
			run = 0
			if r != '\'' {
				plain++
			}
			continue
		}
		if !unicode.IsLetter(r) || r == 'ª' || r == 'º' || r == 'µ' {
			run = 0
			cost += costOfSymbol(before, r, after)
			continue
		}
		letters++
		run++
		if unicode.IsUpper(r) {
			cost += costCapital
			if unicode.IsLower(before) {
				cost += costOdd
			}
		}
		if e == Windows1251 {
			cost += costLetter + 1
			if !strings.ContainsRune(cyrillic, unicode.ToLower(r)) {
				cost += costLetter
			}
			if before != 0 && before < utf8.RuneSelf || after != 0 && after < utf8.RuneSelf {
				cost += costOdd
			}
			continue
		}
		if run > 3 || run == 3 && e == Windows1252 {
			cost += costOdd
		}
		if !fits(before, unicode.ToLower(r), after, e) {
			cost += costOdd
		}
		for l, alphabet := range languages {
			if !strings.ContainsRune(alphabet, unicode.ToLower(r)) {
				foreign[l]++
			}
		}
	}
	if e == Windows1251 {
		return cost
	}
	if letters > 1 && plain == 0 {
		cost += costOdd
	}
	least := letters
	for l := range languages {
		least = min(least, foreign[l])
	}
	return cost + letters*costLetter + least*(costForeign-costLetter)
}

// alphabets are the letters that are not ASCII of the languages written in an encoding: those of one word are one
// language's.
var alphabets = map[Encoding][]string{
	Windows1252: {
		"éèàêçùâîôûëïœü", "óíáéñúüçòèàï", "ãçáéíóõêâúàôü", "üäößéàèç", "øåæöäéüôè", "áíðéóúýþæö", "àèìòùéí", "ëïéüöèêóç", "äõöüšž",
	},
	Windows1250: {"óąęłżśćńź", "íáéžšřčěýůúňťďľôäóöü", "áéöíőüóúű", "čćšžđ", "ăîâşţ"},
}

const cyrillic = "оеаинтсрвлкмдпуяыьгзбчйхжшюцщэф"

// fits reports a letter in a place its languages write it. These are the letters that share a byte with one of
// Central Europe's, as ñ does with ń, ø with ř, and ê with ę.
func fits(before, r, after rune, e Encoding) bool {
	b, a := unicode.ToLower(before), unicode.ToLower(after)
	vowel := func(r rune) bool { return r != 0 && strings.ContainsRune("aeiouyáéíóúü", r) }
	if e == Windows1250 {
		return r != 'ń' || !vowel(a)
	}
	switch r {
	case 'ñ':
		return vowel(a)
	case 'ø':
		return !vowel(b) && (!vowel(a) || a == 'y')
	case 'æ':
		return !vowel(b)
	case 'ê':
		return !strings.ContainsRune("zjkw", b) && (b != 'i' || unicode.IsLetter(a))
	case 'þ':
		return !unicode.IsLetter(b)
	case 'ð':
		return unicode.IsLetter(b)
	case 'ì', 'ù':
		return !unicode.IsLetter(a)
	case 'ã':
		return !unicode.IsLetter(a) || strings.ContainsRune("oesi", a)
	case 'õ':
		return a == 'e'
	case 'œ':
		return a == 'u'
	case 'è':
		return (before != 0 || after == 0) && before < utf8.RuneSelf && (after != 0 || b != 'i')
	}
	return true
}

// costOfSymbol is of a character that is no letter, between two others of its word or at its ends.
func costOfSymbol(before, r, after rune) int {
	opens, closes := unicode.IsLetter(after), unicode.IsLetter(before)
	cost := 0
	if before >= utf8.RuneSelf && !closes {
		// Two symbols together.
		cost = 6
	}
	switch r {
	case utf8.RuneError:
		return cost + costNone
	case '’':
		if opens && closes {
			return cost + costLetter
		}
		return cost + costSymbol + 4
	case '“', '„', '‘', '«', '¿', '¡':
		if closes && opens {
			return cost + costNone
		} else if closes && r != '“' && r != '‘' {
			return cost + costStray
		}
	case '”', '»':
		if opens {
			return cost + costStray
		}
	case '€', '£', '¥', '–', '—', '•':
		if closes && !opens {
			return cost + costNone
		} else if closes || opens {
			return cost + costForeign
		}
	case '°', '²', '³', '¹', '½', '¼', '¾', 'º', 'ª', '®', '™', '©', '±':
		if opens && (r != '°' || !strings.ContainsRune("CFK", after)) {
			return cost + costForeign
		}
		return cost + costSymbol + 2
	case '…', '·', '\u00a0', '§', 'µ', '×':
	default:
		if opens || closes {
			return cost + costNone
		}
		return cost + costStray
	}
	return cost + costSymbol
}

// costOfPairs is of text in an encoding of East Asia, whose characters take a byte or two each.
func costOfPairs(text []byte, e Encoding) int {
	c := codecs[e]
	decoder := c.multi.NewDecoder()
	known := map[[2]byte]int{}
	cost := 0
	// letter says that the character before is an ASCII letter, and not the second byte of another.
	letter := false
	for i := 0; i < len(text); i++ {
		if text[i] < utf8.RuneSelf {
			letter = asciiLetter(rune(text[i]))
			continue
		}
		touched := letter
		letter = false
		if e == ShiftJIS && between(text[i], 0xA1, 0xDF) {
			// Half-width kana, of one byte.
			cost += 10
			if touched || i+1 < len(text) && asciiLetter(rune(text[i+1])) {
				cost += costOdd
			}
			continue
		}
		if !c.lead(text[i]) || i+1 == len(text) || text[i+1] < 0x30 {
			cost += costBroken
			continue
		}
		size := 2
		if e == GB18030 && between(text[i+1], 0x30, 0x39) {
			size = 4
		} else if e == EUCJP && text[i] == 0x8F {
			size = 3
		}
		size = min(size, len(text)-i)
		pair := [2]byte{text[i], text[i+1]}
		of, ok := known[pair]
		if !ok || size > 2 {
			of = costOfPair(decoder, text[i:i+size], e)
			known[pair] = of
		}
		if of == costBroken {
			cost += costBroken
			continue
		}
		i += size - 1
		if touched || i+1 < len(text) && asciiLetter(rune(text[i+1])) {
			of += 3
		}
		cost += of
	}
	return cost
}

// common are the characters a language writes most.
var common = map[Encoding]map[rune]bool{
	GB18030: setOf(simplified), Big5: setOf(traditional), ShiftJIS: setOf(kanji), EUCJP: setOf(kanji), EUCKR: setOf(hangul),
}

func setOf(text string) map[rune]bool {
	out := map[rune]bool{}
	for _, r := range text {
		out[r] = true
	}
	return out
}

// span is a range of an encoding's characters: those of a first byte between two, and a second one from trail up.
type span struct{ from, to, trail byte }

func (p span) holds(raw []byte) bool { return between(raw[0], p.from, p.to) && raw[1] >= p.trail }

// spans are where each encoding has the ordinary characters of its language, and where all that it had before others
// were added to it.
var spans = map[Encoding]struct{ usual, first span }{
	GB18030:  {usual: span{0xB0, 0xD7, 0xA1}, first: span{0xA1, 0xF7, 0xA1}},
	Big5:     {usual: span{0xA4, 0xC6, 0x40}, first: span{0xA1, 0xF9, 0x40}},
	ShiftJIS: {usual: span{0x88, 0x97, 0x40}, first: span{0x81, 0xEA, 0x40}},
	EUCJP:    {usual: span{0xB0, 0xCF, 0xA1}, first: span{0xA1, 0xF4, 0xA1}},
	EUCKR:    {usual: span{0xB0, 0xC8, 0xA1}, first: span{0xA1, 0xFD, 0xA1}},
}

func costOfPair(decoder *encoding.Decoder, raw []byte, e Encoding) int {
	text, err := decoder.Bytes(raw)
	r, size := utf8.DecodeRune(text)
	switch {
	case err != nil || r == utf8.RuneError || size != len(text):
		return costBroken
	case common[e][r]:
		return 11
	case len(raw) > 2 || !spans[e].first.holds(raw) || between32(r, 0xE000, 0xF8FF):
		return costNone
	case between32(r, 0x3040, 0x30FF) && (e == ShiftJIS || e == EUCJP):
		return 9
	case between32(r, 0x3000, 0x303F), between32(r, 0xFF00, 0xFF60):
		return 14
	case spans[e].usual.holds(raw):
		return 17
	}
	return 25
}

const (
	simplified = "的一是不了在人有我他这中大来上国个到说们为子和你地出道也时年得就那要下以生会自着去之过家学对可她里后小么心多天而能好都然没日于起还发成事只作当想看文无开手十用主行方又如前所本见经头面公同三已老从动两长市区名号电话姓址元月" +
		"北京香海广州深圳重庆津成武汉杭南西安苏东山河湖江四川省县镇街路港澳台湾宁波青岛厦门沈阳春连郑沙福建云贵肥昌昆兰太原哈尔滨石庄合" +
		"王李张刘陈杨黄赵吴周徐孙马朱胡林郭何高梁罗宋谢唐韩曹许邓萧冯曾程蔡彭潘袁董余叶蒋杜魏任姚卢钟姜崔谭陆汪范金廖贾韦付白邹孟熊秦邱尹薛伟芳娜敏静丽强磊军洋勇艳杰娟涛明超秀英华慧平刚桂红玉志晓宇欣婷雪鹏飞" +
		"编品产价格数量单位客户订额状态类型称备注司期男女否总计销售商店铺库存图片描述内容标题系统管理员用密码邮箱银账车机视洗衣脑笔书籍食水果苹茶酒牛奶米包鱼肉鸡蛋菜黑蓝绿色新旧完未款货收退换部职务工资入证件项目业信息联通网站服供应"
	traditional = "的一是不了在人有我他這中大來上國個到說們為子和你地出道也時年得就那要下以生會自著去之過家學對可她里裡後小麼心多天而能好都然沒日於起還發成事只作當想看文無開手十用主行方又如前所本見經頭面公同三已老從動兩長市區名號電話姓址元月" +
		"台臺北高雄中南新竹桃園嘉義屏東宜蘭花蓮澎湖基隆彰化雲林投苗栗香港九龍灣仔縣鎮鄉村里路街段巷弄樓室" +
		"陳林黃張李王吳劉蔡楊許鄭謝洪郭邱曾廖賴徐周葉蘇莊呂江何蕭羅簡朱鍾彭游詹胡施沈余趙盧梁顏柯翁魏孫戴范方宋鄧杜傅侯曹薛丁卓馬阮董溫唐藍石蔣古紀姚連馮歐程湯田康姜汪白鄒尤巫美玲明淑芬雅婷怡君志偉俊傑建宏家豪冠宇惠雯麗華秀英" +
		"編品產價格數量單位客戶訂額狀態類型稱備註司期男女否總計銷售商店鋪庫存圖片描述內容標題系統管理員密碼郵箱銀帳車機視洗衣腦筆書籍食水果蘋茶酒牛奶米包魚肉雞蛋菜黑藍綠紅色舊完未款貨收退換部職務工資入證件項目業信息聯通網站服供應"
	kanji = "日一国会人年大十二本中長出三同時政事自行社見月分議後前民生連五発間対上部東者党地合市業内相方四定今回新場金員九入選立開手米力学問高代明実円関決子動京全目表戦経通外最言氏現理調体化田当八六約主題下首意法不来作性的要用制治度務強気小七成期公持野協取都和統以機平総加山思家話世受区領多県続進正安設保改数記院女初北午指権心界支第産結百派点教報済書府活原先共得解名交資予川向際査勝面委告軍文反元重近千考判認画海参売利組知案道信策集在件団別物側任引使求所次水半品昨論計死官増係感特情投示変打男基私各始島直両朝革価式確村提運終挙果西勢減台広容必応演電歳住争談能無再位置企真流格有疑口過局少放税検藤町常校料沢裁状工建語球営空職証土与急止送援供可役構木割聞身費付施切由説転食比難防補車優夫研収断井何南石足違消境神番規術護展態導備宅配副算視条育席着店残線率病質待象域例然早張映限親額形景落準評姿港冷蔵庫洗濯炊飯掃除" +
		"佐鈴橋渡辺伊斎渋谷阪奈浜崎森池阿久松林清橋岡福仙札幌神戸横名屋熊鹿児沖縄広静千葉埼玉茨城栃群丁顧客姓郵便号注文商品単価在庫支払未済備考" +
		"美太郎介一恵裕健翔真由香織陽翼結衣葵蓮"
	hangul = "가각간갈감갑강개객거건검게격결경계고곡골공과관광교구국군권귀규균그극근글금급기긴길김까나난날남내너널네녀년녹농높누눈뉴는능니다단달담당대더덕데도독돈동두드득든들등디따라락란람랑래량러런럼레려력련령례로록론료루류률르른를름리린림립마막만말망매머먼메면명모목무문물미민및바박반발방배백번범법변별병보복본볼부북분불비빈사산살삼상새색생서석선설성세소속손송수순술스습승시식신실심십싸쓰아안않알암압앞애액야약양어억언얼업없에여역연열영예오옥온와완왕외요용우운울원월위유육윤은을음응의이익인일임입있자작잔장재저적전절점접정제조족존종좌주준줄중즉증지직진질집차착찬참창채책처천철청체초촌총최추축출충취층치카코크타탁탄태터테텔토통투트특파판팔패퍼페편평포표품프피필하학한할함합항해행향허험현형혜호혹혼홍화확환활황회획효후훈휴희히"
)
