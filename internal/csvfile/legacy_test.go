package csvfile

import (
	"bytes"
	"strings"
	"testing"

	"golang.org/x/text/encoding/charmap"
)

// TestDetectLegacy holds the guess to whole files of ordinary words, most of a few lines: a wrong one changes every
// letter that is not ASCII, and no row says so.
func TestDetectLegacy(t *testing.T) {
	files := map[Encoding]map[string]string{
		Windows1252: {
			"accents side by side in a header alone": "Código;Descrição;Situação;Preço\n10;Caneta azul;Ativo;2,50\n11;Lapis;Ativo;1,20\n",
			"Portuguese states":                      "id;status\n1;Em aprovação\n2;Ativo\n3;Em produção\n",
			"Portuguese plurals":                     "id;tipo\n1;Opções\n2;Limões\n3;Informações\n",
			"Portuguese names":                       "id;nome;cidade\n1;João Araújo;São Paulo\n2;Conceição Lima;Brasília\n3;Antônio;Maceió\n",
			"a German header":                        "Artikel;Größe;Menge\nHose;42;1\nHemd;43;1\n",
			"German greetings":                       "Kunde;Grüße\nMeier;ja\n",
			"German streets":                         "Name;Straße;Ort\nMeier;Hauptstraße 1;Köln\nÖzil;Übergasse 2;Zürich\n",
			"German capitals":                        "NAME;ORT\nMÜLLER;KÖLN\nGRÖSSE;ÄNDERUNG\n",
			"French states":                          "id;état\n1;créée\n2;annulée\n3;validée\n",
			"one French word":                        "id,statut\n1,créée\n2,payee\n",
			"French names":                           "nom;ville\nHélène;Orléans\nFrançois;Forêt-Noël\nZoé;Août\n",
			"French words":                           "mot\nsœur\ngoût\npère\noù\nnaïve\nÉtats-Unis\nÇa va\n",
			"French quotes and prices":               "article;prix\n« Le Petit Prince »;12\u00a0€\nl’été;3 €\n",
			"one Spanish letter":                     "id,compañía\n1,Telefonica\n2,Repsol\n",
			"Spanish names":                          "id;nombre;año\n1;Peña;2024\n2;Muñoz;2023\n3;Núñez;2022\n4;¿Qué?;2021\n",
			"one Spanish name":                       "name\nJosé\n",
			"Swedish towns":                          "id;ort\n1;Malmö\n2;Västerås\n3;Örebro\n4;Åre\n",
			"Norwegian words":                        "id;vare\n1;Blåbær\n2;Rødgrød\n3;Smør\n4;Ærfugl\n",
			"Danish towns":                           "by\nKøbenhavn\nÅrhus\nHelsingør\nNæstved\nTårnby\n",
			"one Danish name":                        "name\nSøren\n",
			"Finnish words":                          "nimi\nJyväskylä\nHämeenlinna\nPöytä\nYö\n",
			"Icelandic names":                        "nafn\nÞórður\nSigurðsson\nÆgir\n",
			"Italian words":                          "parola\nperché\npiù\ncittà\nlunedì\nciò\nè\ncaffè\n",
			"Catalan words":                          "nom\nBarça\nòpera\ncançó\nVendrell\n",
			"Dutch words":                            "woord\nBelgië\ncoördinatie\nzeeën\n",
			"English with signs":                     "item,note\nKit – 5 pcs,“new”\nIt’s 20°C,5 m²\nPrice,£5\nMark™,© 2024\n",
			"a degree and a price":                   "t,p\n20°,€5\n",
			"names of several countries":             "name\nMüller\nJosé\nSøren\nFrançois\nNuñez\nBjörk\nÅsa\n",
		},
		Windows1250: {
			"Polish towns":         "id;miasto\n1;Łódź\n2;Kraków\n3;Gdańsk\n",
			"one Polish town":      "miasto\nGdańsk\n",
			"Polish names":         "imię;nazwisko\nPaweł;Wiśniewski\nMałgorzata;Zieliński\nŚwiętosława;Dąbrowska\n",
			"Polish words":         "nazwa;ilość\nŻarówka;5\nKsiążka;3\nRęcznik;1\n",
			"Czech names":          "id;jméno\n1;Dvořák\n2;Příbram\n3;Žižkov\n",
			"Czech words":          "název;město\nČerný;České Budějovice\nJiří;Plzeň\nDěčín;Šťastný\n",
			"Hungarian words":      "név;város\nSzőke;Győr\nNagy;Érd\nSzűcs;Gyűjtő\nErdős;Kővágó\n",
			"Slovak words":         "mesto\nKošice\nNitra\nŽilina\nTrenčín\nĽubochňa\n",
			"Croatian names":       "ime\nMarić\nKovačević\nHorvatič\nĐurđević\n",
			"Slovene names":        "ime\nČopič\nŽupančič\nKočevar\n",
			"Romanian towns":       "oraş\nBucureşti\nBraşov\nConstanţa\nTimişoara\n",
			"Polish in capitals":   "MIASTO\nŁÓDŹ\nGDAŃSK\nCZĘSTOCHOWA\n",
			"a Czech header alone": "příjmení;částka\nNovak;5\nSvoboda;6\n",
		},
		Windows1251: {
			"Russian towns":     "город;улица\nМосква;Ленина\nКазань;Мира\n",
			"one Russian town":  "id;name\n1;Москва\n",
			"Russian yes or no": "id;ok\n1;Да\n2;Нет\n",
			"capitals":          "id;name\n1;РОССИЯ\n2;ООО\n",
			"Ukrainian towns":   "місто\nКиїв\nХарків\nЛьвів\n",
			"Bulgarian":         "име\nГеорги\nСофия\nПловдив\n",
		},
		ShiftJIS: {
			"names and places": "番号,氏名,住所\n1,佐藤,大阪府\n2,鈴木,京都府\n3,高橋,神奈川県横浜市\n",
			"one name":         "id,name\n1,山田\n",
			"two names":        "id,name\n1,田中\n2,木村\n",
			"one town":         "id,city\n1,東京\n",
			"katakana":         "コード,商品名\n1,テレビ\n2,ソファ\n3,ﾎﾟｯﾌﾟ\n",
			"half-width":       "id,name\n1,ｶﾒﾗ\n2,ﾃﾚﾋﾞ\n",
			"men and women":    "id,sex\n1,男\n2,女\n",
			"hiragana":         "id,name\n1,さくら\n2,ひまわり\n",
			"kana and Latin":   "id,name\n1,Tシャツ\n2,USBケーブル\n3,Windows版\n",
			"goods":            "商品,価格\n冷蔵庫,50000\n洗濯機,60000\n",
		},
		EUCJP: {
			"names and places": "番号,氏名,住所\n1,佐藤,大阪府\n2,鈴木,京都府\n3,高橋,神奈川県横浜市\n",
			"katakana":         "コード,商品名\n1,テレビ\n2,ソファ\n",
		},
		EUCKR: {
			"names and places": "번호,이름,도시\n1,김민준,서울\n2,이서연,부산\n3,박지훈,대구\n",
			"one town":         "id,city\n1,서울\n",
			"one name":         "id,name\n1,김민준\n",
			"goods":            "제품,가격\n텔레비전,1999\n세탁기,2500\n",
			"with Latin":       "id,name\n1,LG전자\n2,삼성전자\n3,USB케이블\n",
		},
		GB18030: {
			"names and towns": "编号,姓名,城市\n1,张伟,北京\n2,王芳,上海\n3,李娜,广州\n",
			"one town":        "id,city\n1,北京\n",
			"another":         "id,city\n1,西安\n",
			"one name":        "id,name\n1,李娜\n",
			"men and women":   "id,sex\n1,男\n2,女\n",
			"goods":           "产品,价格\n电视机,1999\n洗衣机,2500\n",
			"with Latin":      "id,name\n1,iPhone手机\n2,T恤\n3,A型\n",
			"seldom written":  "id,name\n1,鼹鼠\n2,蜻蜓\n3,螃蟹\n",
			"an address":      "id,地址\n1,广东省深圳市南山区科技园（北区）\n",
		},
		Big5: {
			"names and towns": "編號,姓名,城市\n1,陳大文,台北市\n2,林小明,高雄市\n3,黃美玲,台中市\n",
			"one town":        "id,city\n1,台北\n",
			"another":         "id,city\n1,高雄\n",
			"one name":        "id,name\n1,陳怡君\n",
			"men and women":   "id,sex\n1,男\n2,女\n",
			"goods":           "產品,價格\n電視機,1999\n洗衣機,2500\n",
			"with Latin":      "id,name\n1,iPhone手機\n2,T恤\n",
		},
	}
	for e, list := range files {
		encoder := codecs[e].multi
		if codecs[e].single != nil {
			encoder = codecs[e].single
		}
		for name, text := range list {
			t.Run(string(e)+", "+name, func(t *testing.T) {
				data, err := encoder.NewEncoder().Bytes([]byte(text))
				if err != nil {
					t.Fatal(err)
				}
				// A file of the same lines many times over, and one whose first bytes alone are read.
				for _, data := range [][]byte{data, bytes.Repeat(data, 200)} {
					got, _ := detectEncoding(data, true)
					d := newDecoder(got)
					if read := string(d.decode(nil, data[:min(len(data), len(text)*2)])); got != e && !bytes.HasPrefix([]byte(read), []byte(text)) {
						t.Errorf("%d bytes are read as %s: %.60q", len(data), got, read)
					}
				}
			})
		}
	}
}

// TestDetectLegacyWords reads each four words in a row of a list as a file of their own.
func TestDetectLegacyWords(t *testing.T) {
	lists := map[Encoding]string{
		Windows1252: "Bœuf Nîmes Guimarães maçã avós Öl Sjöö Größenänderung Évora Ibáñez piñata SEÑOR AÇÃO INFORMAÇÃO SITUAÇÃO Curaçao Québec élève hôpital Noël château Übung ÜBUNG Schröder Weiß Weißbier Fußgängerüberweg Gänsefüßchen naïf Citroën Pokémon fiancée crème brûlée Málaga Cádiz Córdoba León Jiménez Gómez López Ramón corazón mañana niño Ñuñoa Logroño Åland Ängelholm Växjö Söderström Håkansson Øst Tromsø Ålesund Æbleskiver Følgebrev smørrebrød Höfði Reykjavík Akureyri cañón português você três irmãos pães corações Lisboa€ Straßenbahn cœur Bär Tür schön für über müde dämmern Mädchen Böhm Büro Prénom Téléphone Numéro Société Désignation Qté Référence Régions Département Préfecture Bénéficiaire",
		Windows1250: "Wrocław Kłodzko Białystok Rzeszów Śląsk środa język źródło żółty łódka zażółć Hradec Králové Ústí Karviná Děkujeme Kateřina Ondřej Řezník dům příklad účet číslo Székesfehérvár könyv ő idő erdő fűtés űr Čačak Đorđe Šibenik Niš Košice Piaţa Călăraşi Mureş Zelený Bílý Cukrářství Množství Dostawa Zamówienie Płatność Częstochowa",
		Windows1251: "Привет Цена Количество Товар Имя Фамилия Улица Дата Заказ Клиент Иван Пётр Сергей ДА НЕТ да нет руб кг шт Хлеб Молоко Сыр Чай Кофе Екатеринбург Новосибирск Юг Щука ЗАО Беларусь Україна Їжа",
		ShiftJIS:    "名古屋 大野 伊藤 渡辺 中村 小林 加藤 吉田 山本 井上 数量 価格 日付 単価 合計 りんご バナナ みかん 牛乳 株式会社 有限会社 札幌 福岡 仙台 広島 京都 奈良 鹿児島 ﾀﾅｶ ﾔﾏﾀﾞ サイズ カラー レッド 赤 青 黒 白 北海道 靴 帽子 鉛筆 消しゴム",
		EUCKR:       "감자 고구마 사과 바나나 딸기 우유 빵 커피 노트북 휴대폰 컴퓨터 가격 수량 주문 고객 주소 전화번호 인천 광주 대전 울산 제주 강남구 최지우 정우성 이병헌 송혜교 남 여 예 아니오 빨강 파랑",
		GB18030:     "手机 数量 日期 天津 重庆 深圳 南京 杭州 成都 武汉 苏州 青岛 赵敏 周杰伦 刘德华 陈静 杨洋 是 否 男 女 红色 蓝色 苹果 香蕉 牛奶 面包 咖啡 铅笔 橡皮 鞋子 帽子 有限公司 已发货 待付款 哈尔滨 乌鲁木齐 呼和浩特",
		Big5:        "手機 數量 日期 台南 新竹 嘉義 花蓮 屏東 桃園 基隆 周杰倫 劉德華 蔡依林 是 否 男 女 紅色 藍色 蘋果 香蕉 牛奶 麵包 咖啡 鉛筆 橡皮擦 鞋子 帽子 有限公司 已出貨 待付款 九龍 沙田 元朗",
	}
	for e, list := range lists {
		encoder := codecs[e].multi
		if codecs[e].single != nil {
			encoder = codecs[e].single
		}
		words := strings.Fields(list)
		for i := range len(words) - 3 {
			text := "id,name\n1," + strings.Join(words[i:i+4], "\n2,") + "\n"
			data, err := encoder.NewEncoder().Bytes([]byte(text))
			if err != nil {
				t.Fatal(err)
			}
			got, _ := detectEncoding(data, true)
			d := newDecoder(got)
			if read := string(d.decode(nil, data)); read != text {
				t.Errorf("%s %q is read as %s, %q", e, words[i:i+4], got, read)
			}
		}
	}
}

// TestNearlyUTF8 is a file in UTF-8 with a byte that is not: its other letters stay, and the row is marked.
func TestNearlyUTF8(t *testing.T) {
	f := open(t, []byte("id,name\n1,José\n2,Łódź\n3,東京\n4,x\xE9y\n"), Options{})
	if err := f.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	if e, s := f.Layout().Encoding, f.Stats(); e != UTF8 || s.Unreadable != 1 {
		t.Errorf("read as %s, with %d rows unreadable", e, s.Unreadable)
	}
}

// TestHoles are the bytes a Windows encoding has no character for: a row that holds one is marked.
func TestHoles(t *testing.T) {
	for e, c := range codecs {
		if c.single == nil {
			continue
		}
		var holes []byte
		for b := range 256 {
			if c.single.DecodeByte(byte(b)) == '\uFFFD' {
				holes = append(holes, byte(b))
			}
		}
		if !bytes.Equal(holes, c.holes) {
			t.Errorf("%s has none for % X, not % X", e, holes, c.holes)
		}
	}
	data, _ := charmap.Windows1252.NewEncoder().Bytes([]byte("name,v\nnoir café,1\nplain,2\n"))
	f := open(t, append(data, "bad\x81,3\n"...), Options{})
	if err := f.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s := f.Stats(); f.Layout().Encoding != Windows1252 || s.Unreadable != 1 || s.Problems[0].Row != 2 {
		t.Errorf("read as %s, stats are %+v", f.Layout().Encoding, s)
	}
}
