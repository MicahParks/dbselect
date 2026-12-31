package testdata

import "strings"

// The lists are this package's own. A list's order and length decide the values a seed gives, so a list only changes
// with its generator's version. Every word is ASCII: any character set holds it, and a length counts it the same in
// characters and in bytes.

func words(text string) []string { return strings.Fields(text) }

func phrases(text string) []string {
	out := strings.Split(strings.TrimSpace(text), "\n")
	for i, line := range out {
		out[i] = strings.TrimSpace(line)
	}
	return out
}

var firstNames = words(`
Ada Adrian Aisha Alan Alice Amara Amir Ana Andre Anika Anton Arjun Astrid Aya Beatriz Ben Bianca Bruno Callum Camila
Carl Carmen Cedric Chloe Clara Colin Dalia Daniel Daria David Deepa Diego Dina Dylan Edith Elena Eli Elsa Emil Emma
Erik Esther Eva Farah Felix Fiona Frank Freya Gabriel Gemma George Gita Grace Hana Harriet Hassan Heidi Hugo Ibrahim
Ida Imani Ines Irene Isaac Ivan Ivy Jack Jada Jamal James Jana Jasper Joan Jonas Jorge Julia Kai Karim Katya Keiko
Kofi Lars Laura Leila Leo Lena Liam Lila Lina Louis Lucia Lucy Luka Mabel Maja Malik Marco Maria Marta Maya Mei Milo
Mina Mira Musa Nadia Naomi Nico Nina Noah Nora Olga Oliver Omar Oscar Otto Paula Pedro Petra Priya Rafael Rania Ravi
Rosa Ruth Sam Sana Sara Selma Simon Sofia Stella Tara Tess Theo Thomas Tomas Uma Vera Victor Vikram Wanda Yara Yusuf
Zara Zoe`)

var lastNames = words(`
Abbott Acosta Adler Ahmed Alder Almeida Anders Archer Ashby Baker Banerjee Barlow Becker Bennett Berg Bishop Blake
Bloom Bowen Brandt Brooks Calder Cardoso Carver Castillo Chandra Clarke Cohen Cole Conrad Costa Cruz Dahl Dalton Darby
Davies Delgado Desai Diaz Doyle Dunn Eklund Ellis Emerson Farrow Fischer Flores Forsyth Foster Fraser Fuentes Garcia
Gibson Goldberg Grant Greene Gupta Hale Hansen Harper Hassan Hayes Hoffman Holt Howard Hughes Ibarra Ingram Ito Jacobs
Jansen Jensen Joshi Kane Kaplan Keller Khan Kim Klein Kowalski Kumar Lambert Larsen Lewis Lindgren Lopez Lowe Lund
Madsen Malone Marsh Martin Mbeki Mendez Meyer Mills Mitchell Moreno Morgan Morris Nakamura Navarro Nelson Novak Nowak
Obi Okafor Okoye Olsen Ortega Osborne Palmer Parker Patel Pereira Perry Petrov Pham Quinn Ramirez Reed Reyes Rhodes
Rivera Rojas Romero Rossi Rowe Russo Sato Schmidt Shah Sharma Shaw Silva Singh Sloane Soto Stone Suzuki Tanaka Tate
Torres Tran Turner Vance Vargas Vega Wagner Walsh Ward Watanabe Weber Wells West Wilde Winter Wolfe Wright Yamada
Young Zimmer`)

var jobTitles = phrases(`
Account Manager
Accountant
Administrative Assistant
Analyst
Buyer
Customer Support Agent
Data Engineer
Database Administrator
Designer
Director of Operations
Editor
Electrician
Engineering Manager
Financial Controller
Human Resources Manager
Legal Counsel
Marketing Manager
Mechanic
Nurse
Office Manager
Pharmacist
Product Manager
Project Coordinator
Quality Inspector
Receptionist
Recruiter
Sales Representative
Security Engineer
Software Engineer
Store Manager
Systems Administrator
Teacher
Technical Writer
Vice President of Sales
Warehouse Supervisor`)

var departments = phrases(`
Accounting
Customer Support
Design
Engineering
Facilities
Finance
Human Resources
Information Technology
Legal
Logistics
Marketing
Operations
Procurement
Product
Quality
Research
Sales
Security
Training
Warehouse`)

var (
	companyFirst = words(`Amber Anchor Apex Aspen Beacon Birch Blue Bright Cedar Clear Cobalt Copper Coral Crescent Crown
		Delta Eagle Elm Ember Evergreen Falcon Fern First Forge Golden Granite Green Harbor Hazel High Indigo Iron Ivory
		Juniper Lake Lantern Maple Meadow Midland North Oak Onyx Orchard Pine Pioneer Quarry Red River Silver Sky Solar
		Stone Summit Sun Swift Tidal Union Valley Vista West Willow Winter`)
	companySecond = words(`bridge brook crest dale field ford gate grove haven hill land leaf light line mark mill peak
		point port ridge river side spring stone stream view ward water way wood works yard`)
	companyLast = words(`Analytics Associates Bakery Books Brothers Capital Clinic Consulting Design Electric Energy
		Engineering Farms Foods Freight Group Holdings Hotels Industries Labs Logistics Manufacturing Media Networks
		Optics Partners Press Software Studio Supply Systems Textiles Tools Trading Travel Ventures`)
)

var (
	streetNames = words(`Acorn Alder Ash Bay Beech Birch Bridge Canal Cedar Chapel Cherry Church Clover College Cottage
		Creek Dogwood Elm Fairview Fern Forest Garden Grove Harbor Hawthorn Hazel Hickory High Highland Hill Hillside
		Holly Juniper King Lake Lakeview Laurel Lincoln Linden Locust Magnolia Main Maple Market Meadow Mill Mulberry Oak
		Orchard Park Pearl Pine Pleasant Poplar Prospect Queen Railroad Ridge River Rose School Spring Spruce Station
		Summit Sunset Sycamore Tower Union Valley View Walnut Washington Water Willow Wood`)
	streetKinds = words(`Street Street Street Avenue Avenue Road Road Lane Drive Drive Court Way Place Boulevard Terrace`)
	streetUnits = words(`Apt Apt Suite Unit Floor`)
)

// place is a city with what goes with it, so a row's address agrees with itself. Postal is a pattern of the country's
// codes in the region.
type place struct {
	city, region, regionCode, country, code, code3, postal, zone, language, currency string
	// latitude and longitude are in ten-thousandths of a degree.
	latitude, longitude int64
}

// placesOf reads a line for each place.
func placesOf(text string) []place {
	var out []place
	for _, line := range phrases(text) {
		f := strings.Split(line, "|")
		out = append(out, place{
			city: f[0], region: f[1], regionCode: f[2], country: f[3], code: f[4], code3: f[5], postal: f[6], zone: f[7], language: f[8], currency: f[9],
			latitude: mustScaled(f[10], coordinatePlaces), longitude: mustScaled(f[11], coordinatePlaces),
		})
	}
	return out
}

var places = placesOf(`
Austin|Texas|TX|United States|US|USA|787[0-5][0-9]|America/Chicago|en|USD|30.2672|-97.7431
Boston|Massachusetts|MA|United States|US|USA|021[0-3][0-9]|America/New_York|en|USD|42.3601|-71.0589
Chicago|Illinois|IL|United States|US|USA|606[0-5][0-9]|America/Chicago|en|USD|41.8781|-87.6298
Denver|Colorado|CO|United States|US|USA|802[0-4][0-9]|America/Denver|en|USD|39.7392|-104.9903
Portland|Oregon|OR|United States|US|USA|972[0-3][0-9]|America/Los_Angeles|en|USD|45.5152|-122.6784
Richmond|Virginia|VA|United States|US|USA|232[0-3][0-9]|America/New_York|en|USD|37.5407|-77.4360
Seattle|Washington|WA|United States|US|USA|981[0-9][0-9]|America/Los_Angeles|en|USD|47.6062|-122.3321
Atlanta|Georgia|GA|United States|US|USA|303[0-4][0-9]|America/New_York|en|USD|33.7490|-84.3880
Phoenix|Arizona|AZ|United States|US|USA|850[0-5][0-9]|America/Phoenix|en|USD|33.4484|-112.0740
Toronto|Ontario|ON|Canada|CA|CAN|M[4-6][A-H] [1-9][A-H][1-9]|America/Toronto|en|CAD|43.6532|-79.3832
Montreal|Quebec|QC|Canada|CA|CAN|H[2-4][A-H] [1-9][A-H][1-9]|America/Toronto|fr|CAD|45.5019|-73.5674
Vancouver|British Columbia|BC|Canada|CA|CAN|V[5-6][A-H] [1-9][A-H][1-9]|America/Vancouver|en|CAD|49.2827|-123.1207
Mexico City|Mexico City|CMX|Mexico|MX|MEX|0[1-9][0-9]{3}|America/Mexico_City|es|MXN|19.4326|-99.1332
Guadalajara|Jalisco|JAL|Mexico|MX|MEX|44[1-9][0-9]{2}|America/Mexico_City|es|MXN|20.6597|-103.3496
Sao Paulo|Sao Paulo|SP|Brazil|BR|BRA|0[1-5][0-9]{3}-[0-9]{3}|America/Sao_Paulo|pt|BRL|-23.5505|-46.6333
Curitiba|Parana|PR|Brazil|BR|BRA|8[0-2][0-9]{3}-[0-9]{3}|America/Sao_Paulo|pt|BRL|-25.4284|-49.2733
Buenos Aires|Buenos Aires|BA|Argentina|AR|ARG|C1[0-4][0-9]{2}|America/Argentina/Buenos_Aires|es|ARS|-34.6037|-58.3816
Santiago|Santiago|RM|Chile|CL|CHL|8[1-3][0-9]{5}|America/Santiago|es|CLP|-33.4489|-70.6693
London|England|ENG|United Kingdom|GB|GBR|SE1 [1-9][A-H][A-H]|Europe/London|en|GBP|51.5072|-0.1276
Leeds|England|ENG|United Kingdom|GB|GBR|LS[1-9] [1-9][A-H][A-H]|Europe/London|en|GBP|53.8008|-1.5491
Edinburgh|Scotland|SCT|United Kingdom|GB|GBR|EH[1-9] [1-9][A-H][A-H]|Europe/London|en|GBP|55.9533|-3.1883
Dublin|Leinster|L|Ireland|IE|IRL|D0[1-9] [A-H][1-9][A-H][1-9]|Europe/Dublin|en|EUR|53.3498|-6.2603
Paris|Ile-de-France|IDF|France|FR|FRA|750[0-1][1-9]|Europe/Paris|fr|EUR|48.8566|2.3522
Lyon|Auvergne-Rhone-Alpes|ARA|France|FR|FRA|6900[1-9]|Europe/Paris|fr|EUR|45.7640|4.8357
Berlin|Berlin|BE|Germany|DE|DEU|1[0-3][1-5][0-9]{2}|Europe/Berlin|de|EUR|52.5200|13.4050
Hamburg|Hamburg|HH|Germany|DE|DEU|2[0-2][0-3][0-9]{2}|Europe/Berlin|de|EUR|53.5511|9.9937
Munich|Bavaria|BY|Germany|DE|DEU|8[0-1][3-9][0-9]{2}|Europe/Berlin|de|EUR|48.1351|11.5820
Amsterdam|North Holland|NH|Netherlands|NL|NLD|10[1-9][0-9] [A-H][A-H]|Europe/Amsterdam|nl|EUR|52.3676|4.9041
Brussels|Brussels|BRU|Belgium|BE|BEL|1[0-2][0-9]0|Europe/Brussels|fr|EUR|50.8503|4.3517
Zurich|Zurich|ZH|Switzerland|CH|CHE|80[0-5][0-9]|Europe/Zurich|de|CHF|47.3769|8.5417
Vienna|Vienna|W|Austria|AT|AUT|1[0-2][1-9]0|Europe/Vienna|de|EUR|48.2082|16.3738
Madrid|Madrid|MD|Spain|ES|ESP|280[0-5][0-9]|Europe/Madrid|es|EUR|40.4168|-3.7038
Valencia|Valencia|VC|Spain|ES|ESP|460[0-2][0-9]|Europe/Madrid|es|EUR|39.4699|-0.3763
Lisbon|Lisbon|LI|Portugal|PT|PRT|1[0-9]{3}-[0-9]{3}|Europe/Lisbon|pt|EUR|38.7223|-9.1393
Milan|Lombardy|LOM|Italy|IT|ITA|201[0-6][0-9]|Europe/Rome|it|EUR|45.4642|9.1900
Bologna|Emilia-Romagna|EMR|Italy|IT|ITA|401[2-4][0-9]|Europe/Rome|it|EUR|44.4949|11.3426
Copenhagen|Capital Region|HS|Denmark|DK|DNK|[1-2][0-9]00|Europe/Copenhagen|da|DKK|55.6761|12.5683
Stockholm|Stockholm|AB|Sweden|SE|SWE|11[1-6] [2-5][0-9]|Europe/Stockholm|sv|SEK|59.3293|18.0686
Oslo|Oslo|OSL|Norway|NO|NOR|0[1-5][5-8][0-9]|Europe/Oslo|no|NOK|59.9139|10.7522
Helsinki|Uusimaa|UUS|Finland|FI|FIN|00[1-5][0-9]0|Europe/Helsinki|fi|EUR|60.1699|24.9384
Warsaw|Mazovia|MZ|Poland|PL|POL|0[0-4]-[0-9]{3}|Europe/Warsaw|pl|PLN|52.2297|21.0122
Prague|Prague|PRG|Czechia|CZ|CZE|1[1-9]0 00|Europe/Prague|cs|CZK|50.0755|14.4378
Athens|Attica|ATT|Greece|GR|GRC|1[0-1][4-7] [0-9]{2}|Europe/Athens|el|EUR|37.9838|23.7275
Istanbul|Istanbul|IST|Turkey|TR|TUR|34[0-9]{3}|Europe/Istanbul|tr|TRY|41.0082|28.9784
Cairo|Cairo|CAI|Egypt|EG|EGY|11[5-8][0-9]{2}|Africa/Cairo|ar|EGP|30.0444|31.2357
Lagos|Lagos|LAG|Nigeria|NG|NGA|10[0-2][1-9][0-9]{2}|Africa/Lagos|en|NGN|6.5244|3.3792
Nairobi|Nairobi|NBO|Kenya|KE|KEN|00[1-6]00|Africa/Nairobi|en|KES|-1.2921|36.8219
Cape Town|Western Cape|WC|South Africa|ZA|ZAF|80[0-1][0-9]|Africa/Johannesburg|en|ZAR|-33.9249|18.4241
Dubai|Dubai|DU|United Arab Emirates|AE|ARE|00000|Asia/Dubai|ar|AED|25.2048|55.2708
Mumbai|Maharashtra|MH|India|IN|IND|4000[0-9]{2}|Asia/Kolkata|hi|INR|19.0760|72.8777
Bengaluru|Karnataka|KA|India|IN|IND|5600[0-9]{2}|Asia/Kolkata|en|INR|12.9716|77.5946
Singapore|Singapore|SG|Singapore|SG|SGP|[0-7][1-9][0-9]{4}|Asia/Singapore|en|SGD|1.3521|103.8198
Bangkok|Bangkok|BKK|Thailand|TH|THA|10[1-9][0-9]0|Asia/Bangkok|th|THB|13.7563|100.5018
Hanoi|Hanoi|HN|Vietnam|VN|VNM|1[0-5]0000|Asia/Ho_Chi_Minh|vi|VND|21.0278|105.8342
Tokyo|Tokyo|TYO|Japan|JP|JPN|1[0-9]{2}-00[0-9]{2}|Asia/Tokyo|ja|JPY|35.6762|139.6503
Osaka|Osaka|OSA|Japan|JP|JPN|5[3-5][0-9]-00[0-9]{2}|Asia/Tokyo|ja|JPY|34.6937|135.5023
Seoul|Seoul|SEO|South Korea|KR|KOR|0[1-8][0-9]{3}|Asia/Seoul|ko|KRW|37.5665|126.9780
Sydney|New South Wales|NSW|Australia|AU|AUS|20[0-9]{2}|Australia/Sydney|en|AUD|-33.8688|151.2093
Melbourne|Victoria|VIC|Australia|AU|AUS|30[0-9]{2}|Australia/Melbourne|en|AUD|-37.8136|144.9631
Auckland|Auckland|AUK|New Zealand|NZ|NZL|10[1-7][0-9]|Pacific/Auckland|en|NZD|-36.8509|174.7645`)

var (
	productFirst = words(`Classic Compact Cordless Deluxe Digital Everyday Folding Foldable Heavy Insulated Leather
		Lightweight Magnetic Mini Modern Organic Portable Premium Quiet Recycled Rugged Slim Smart Soft Solid Stackable
		Steel Travel Vintage Waterproof Wireless Wooden`)
	productSecond = words(`Alarm Backpack Bench Blanket Blender Bookcase Bottle Bowl Camera Candle Chair Charger Clock
		Compass Cooler Desk Drill Fan Flashlight Garden Gloves Hammer Headphones Heater Helmet Jacket Kettle Keyboard
		Knife Ladder Lamp Lantern Mirror Monitor Mouse Mug Notebook Pan Pillow Printer Radio Router Rug Scale Scarf
		Shelf Speaker Stand Stool Table Tent Thermostat Toaster Toolbox Towel Tripod Umbrella Vase Wallet Watch`)
	categories = phrases(`
		Appliances
		Arts and Crafts
		Automotive
		Baby
		Beauty
		Books
		Camping
		Clothing
		Electronics
		Furniture
		Games
		Garden
		Grocery
		Health
		Home
		Jewelry
		Kitchen
		Lighting
		Music
		Office
		Outdoors
		Pet Supplies
		Shoes
		Sports
		Stationery
		Tools
		Toys
		Travel`)
	colors = words(`amber black blue bronze brown coral cream crimson cyan gold gray green indigo ivory khaki lavender
		lime magenta maroon mint navy olive orange pink plum purple red rose silver tan teal turquoise violet white
		yellow`)
	sizes = words(`XS S M L XL XXL`)
)

// The text generators' words: a sentence is an opening, a subject, a verb, and an object.
var (
	textSubjects = phrases(`
		the order
		the customer
		the last delivery
		the invoice
		our supplier
		the second box
		the new version
		the report
		the warehouse
		the account
		the meeting
		the replacement part
		this item
		the package
		the support team
		the contract
		the schedule
		the first batch
		the refund
		the office`)
	textVerbs = phrases(`
		arrived with
		needs
		was changed after
		is waiting for
		was approved before
		mentions
		replaces
		was sent with
		depends on
		came back without
		will follow
		includes
		was moved after
		does not match
		was checked against`)
	textObjects = phrases(`
		the signed form
		a missing label
		the earlier request
		two spare parts
		the updated address
		a new date
		the original quote
		the wrong size
		a handwritten note
		the monthly summary
		the second approval
		an extra charge
		the full list
		a short delay
		the agreed price
		the morning call
		a different color
		the final count
		the old label
		a full refund`)
	textEndings = phrases(`
		by the end of the week
		as agreed on the phone
		once the payment clears
		before the holiday
		without any extra cost
		and nobody has replied yet
		since the last review
		for the third time
		at the front desk
		according to the log`)
	plainWords = words(`account agenda anchor answer apple april arrow atlas autumn balance basket beacon border branch
		bridge bright bronze bucket button cable candle canvas carbon castle cedar center chapter circle clay cloud coast
		copper corner cotton county crystal current custom daily decade delta desert detail device distant double draft
		early eastern echo effort eleven ember empty engine equal evening fabric factor family famous feature field final
		folder forest formal fourth frame fresh future garden gentle glass global golden grain harbor hidden hollow
		honest index island journal kettle ladder lantern laser lemon letter level linen little local lunar maple margin
		marine market meadow medium metal middle mineral minute mirror modern morning mountain narrow native nature
		needle north number ocean olive open orange orbit order paper parcel pattern pearl pencil pepper planet pocket
		polar proper public quarter quiet random rapid record regular remote report ribbon river round rubber sample
		season second shadow signal silent silver simple single sketch smooth solar south special spiral spring square
		stable station steady stone storm stream summer sunset supply surface system table temple thunder ticket timber
		timely tunnel twelve update upper urban useful valley velvet vessel village violet vital walnut weekly western
		window winter wonder yellow`)
)

var (
	domains    = words(`example.com example.org example.net`)
	urlPaths   = words(`about account articles blog cart catalog contact docs events help home images jobs news orders pages photos press products profile reports search shop support tags team`)
	extensions = words(`csv docx gif html jpg json md mp4 pdf png pptx svg txt webp xlsx xml zip`)
	mimeTypes  = words(`application/json application/pdf application/xml application/zip audio/mpeg image/gif image/jpeg image/png image/svg+xml image/webp text/csv text/html text/markdown text/plain video/mp4`)
	userAgents = phrases(`
		Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36
		Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36
		Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Safari/605.1.15
		Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36
		Mozilla/5.0 (X11; Linux x86_64; rv:127.0) Gecko/20100101 Firefox/127.0
		Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:127.0) Gecko/20100101 Firefox/127.0
		Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1
		Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Mobile Safari/537.36
		curl/8.8.0`)
	locales = words(`cs-CZ da-DK de-DE en-AU en-CA en-GB en-US es-ES es-MX fi-FI fr-CA fr-FR it-IT ja-JP ko-KR nl-NL no-NO pl-PL pt-BR pt-PT sv-SE tr-TR vi-VN`)
	// areaCodes are of numbers whose exchange is 555 and whose line is from 0100 to 0199, which North America keeps for
	// fiction.
	areaCodes = words(`201 202 206 212 213 215 216 303 305 312 313 314 317 402 404 405 410 412 414 415 502 503 504 505 512 513 515 602 603 605 612 614 615 617 619 701 702 703 704 713 716 718 801 802 804 808 901 904 907 919`)
	// cards are the numbers the card networks and payment providers publish for tests. None is anyone's.
	cards = []card{
		{"4242424242424242", "Visa"}, {"4000056655665556", "Visa"}, {"4111111111111111", "Visa"}, {"4012888888881881", "Visa"},
		{"5555555555554444", "Mastercard"}, {"2223003122003222", "Mastercard"}, {"5200828282828210", "Mastercard"}, {"5105105105105100", "Mastercard"},
		{"378282246310005", "American Express"}, {"371449635398431", "American Express"},
		{"6011111111111117", "Discover"}, {"6011000990139424", "Discover"},
		{"3056930009020004", "Diners Club"}, {"36227206271667", "Diners Club"}, {"3566002020360505", "JCB"},
	}
)

type card struct{ number, brand string }
