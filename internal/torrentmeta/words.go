package torrentmeta

import (
	"strings"

	"github.com/Anastylosis/FSS/internal/lazyre"
)

func wordSet(list string) map[string]bool {
	set := map[string]bool{}
	for w := range strings.FieldsSeq(list) {
		set[w] = true
	}
	return set
}

// stores sell or host other people's videos, so they are never the studio.
var stores = wordSet(`
	manyvids mv onlyfans of onlyfan fansly clips4sale c4s iwantclips iwc loyalfans fancentro
	justforfans jff patreon pornhub pornhubpremium modelhub xvideos xvideosred xhamster xnxx
	faphouse youporn redtube spankbang eporner redgifs chaturbate camsoda myfreecams mfc
	stripchat bongacams streamate apclips yourvids niteflirt sextpanther unlockd admireme
	sexlikereal slr povr vrporn avnstars gumroad snapchat mymfans fanvue ismygirl pornbox
`)

// categoryWords mark a tag as a category wherever they stand in it. Words that
// are also common in names ("rose", "love", "young") are left out.
var categoryWords = wordSet(`
	69ing accent age ahegao amateur american anal animation ass asses asshole assholes athletic
	attire audio average babe babes babysitter backdoor bald ball ballet balls barefoot bathroom
	bathtub bbc bbw bdsm  bed bedroom begging belly belt bikini blackmail blindfold blonde
	blondes blowbang blowjob blowjobs body bondage boobs boob boots booty bondaged bottomless
	boyfriend bra braces braids breast breasts breeding  brother brunette bubble bukkake
	 butt buttplug camera cameltoe camgirl  casting caught caucasian censored chastity
	cheating cheerleader chinese choking christmas chubby classroom cleavage clit closeup clothed
	clothes clothing cock cocks colombian college compilation completion condom contact corset
	cosplay costume couch cougar  couples cousin cowgirl  creampie creampies cuckold
	cum cumming cumshot cumshots cunnilingus cup curvy dad daddy dance dancing dating daughter
	deepthroat degradation denial denim desk  dildo dildos doctor doggy doggystyle domination
	dominatrix  double dress drinking dungeon ebony edging ejaculation emo encouragement
	 enema erotic european eyes exhibitionist eating face facefuck facesitting facial
	facials family fantasies fantasy fat father feet female females femdom fetish ffm fingering
	fingernails fingers fishnet fishnets fisting fitness floor foot footjob footwear forced foreplay
	foursome freckles   friends fuck fucked fucking futanari gag gagged gagging games
	gangbang gape gaping garter genital  gilf girl girlfriend girlfriends girls glasses
	gloryhole gloves goth grandma grandmother granny grinding grool groping gym hair haired hairy
	halloween handcuffs handjob handjobs hardcore heels hentai hitachi homemade homewrecker
	hospital hot hotel hotwife housewife huge humiliation humping husband hypnosis implants
	impregnation incest indoor instruction insertion interracial interview italian jacuzzi
	japanese jav jeans jerk jewelry joi kink kinky  kissing kitchen labia lactation lap
	latex  leather legs leggings lesbian lesbians licking lingerie lips lipstick living lube
	machine maid makeup male males masseuse massage masturbating masturbation mature maturbation
	milf milfs milking mindfuck miniskirt  missionary mmf mom mommy moaning mother mouth
	muscle muscular nails narrative natural neighbor nipple nipples nude nudity nun nurse nylon
	nylons office oil oiled older onlyfans open oral orgasm orgasms orgy outdoor outdoors outfit
	pantie panties panty pantyhose pants parody parties party passionate penetration penis petite
	pierced piercing piercings pigtails piledriver piss pissing plot plug police ponytail 
	poolside pornstar pornstars porn position pov pregnant prone prostate public pubic pubes puffy
	pumps punishment pussies pussy ride riding rimjob rimming robe role roleplay romance romantic
	room rope rough rubbing russian sandals school schoolgirl secretary seduction sensual sex sexy
	shave shaved shaving shirt shoe shoes shoplifting shorts shower sideways sister skinny skirt
	slapping slave slim sloppy slut sneakers socks sofa softcore soles solo son spanking spit
	spooning spread spreading squirt squirting standing step stepbro stepbrother stepdad
	stepdaughter stepfather stepmom stepmommy stepmother stepsis stepsister stepson stockings
	  strapon strap striptease student sub submission submissive suck sucking
	swallow swallowing swallows swap swapping swimsuit swingers table taboo  talk  tanlines
	tanned tattoo tattooed tattoos tease teasing teacher teen teens tentacles thick thigh thighs
	thong threesome throat throatfuck tied tit titfuck tits titties titty toe toes toilet tongue
	topless toy toys transgender transsexual tribbing trimmed twerking twosome uncensored
	underwear uniform upskirt vagina vaginal vampire vibrator viennese  virgin virtual
	voyeur wedding wet whipping  wife woman women workout worship wrestling yoga younger
	3d position positions scene scenes series video videos film movie language subtitles subtitled
	subs pack collection split watermark watermarks uploader reality experience  webcam 
	secret society control  mind anatomy condition height     oyster
	degrees dangling nose septum navel clamps clothespins corporal discipline bodysuit catsuit
	stockinged cougars boy boys toyboy man men   virtual1on1  stretch  skin scars
	implant enhanced fake realistic  jobs   coworker employee interviewed fansite siterip
	megapack paysite ppv freeuse breakfast shop store outdoorsy forest  couchsex deleted
	education therapy therapist patient medical exam thicc booty squats loads load facials gooning
	kidnapping hostage robbery burglar mask masked bodypaint shibari hogtied hogtie bound restraints
	stick sticking stuck
	award awards nominated biting print pulling press wax warmers motion light toenails bodystocking bodystockings
	view kingdom years old virginity goth stage outie innie anniversary areola areolas birthday bathing
`)

// categoryTags are categories only as a whole tag, because the word also
// occurs in names.
var categoryTags = wordSet(`
	abs afro alcohol alien aliens alt angry arab asian aunt australian awkward backyard bang bar
	begging belarusian binaural bimbo bisexual black blouse blue bondage bossy brazilian bride
	buttrose bully cabin cage caged camping candy caning cap casual character cheater chestnut
	choker classy cleaner cleaning closet coach coed coercion comforting confession confrontation
	contract converse cowboy cowgirls coworker crazy creamy cruel crop crying cuddling cuckquean
	cult curious cutie czech dark debut depraved desperation desire detention devil dirty disgust
	doggystyle domme dominant drama dream drooling drugged drunk dutch earrings elf embarrassment
	ethnic eurasian exercise experiment extreme fauxcest fauxjob feline firebush fit fivesome
	flexible flirting flogging foreign fondling forbidden frottage fun gamer gentle giantess ginger
	glamour glasses gonzo gothic gown grandmothers group gun hairless hammock handyman hapa happy
	harem hat hd headband heteroflexible hiking hippie holiday hooker horny horror hungarian
	immersive indian indonesian initiation innocent insatiable instruction intense international
	interrogation intimate jealous jealousy kidnapped kimono knife lace lap latin latino leash
	leopard lesson lotion lust maledom married massagetherapist masseur messy metal mexican
	mfmf military mistress mmff mmmf modelesque money monster motorboating mov moving multiple
	nervous nightgown norwegian nymphomaniac obsession outside pain painal pajamas pale parents
	peeping persian phone photo photos picset pink plumber plump polish possession posing powerplay
	practice prejac pretty preview prison prisoner professional professor psycho psychedelic
	purple rain realtor reclining red redhead reflection relaxed religious reluctant remastered
	reluctance restaurant restraint revenge ritual robot roommate sadism satin saggy scissoring
	scottish screaming scrubs secretive seductive seductress serbian sharing shaking sheer short shy
	silent silicone simulated singing sleeping sleepover sleepwear slender slim small smiling
	smoking smothering sneaky sneaking soapy spanish spitting sport sportswear spying stacked
	stalker stocking storytelling story stripper stripping studio succubus sultry summer
	superhero surprise sweater sweat swinger sybian tears tender thanksgiving threats tiara tiny
	toes tomboy touching train trance trans transformation transgirl trippy tutor tutoring
	twins undressing upscale upscaled veil vietnamese viagra vignette vignettes violent voluptuous
	vore waitress walking washing watching whispering wig winter witch witches wrapped wrinkled
	yellow young 1on1 2on1 2on2 1on2 3on1 4on1 5on1 5some 69 bts custom exclusive homemade request
	req requested new vr amwf compilation bonus trailer teaser full assfucked
	white brown dick guy guys bush cam car tan tall tail pool cream doll magic french english german british vintage breath play size job work boss stranger friend mirror show straight couple long big large little medium first second 1st 2nd 3rd
	marks kiss beach latina busty deep
`)

// places and thingWords make a tag doubtful as a performer.
var places = func() map[string]bool {
	m := wordSet(`
		africa amsterdam argentina asia athens atlanta australia austria bali bangkok barcelona beijing belgium
		berlin boston brazil brooklyn budapest california canada chicago china colombia cuba dallas denver detroit
		dubai dublin england europe florida france geneva germany greece havana hawaii hollywood houston
		hungary ibiza iceland india ireland istanbul italy japan kyoto lisbon london madrid malibu manhattan
		mexico miami milan montreal moscow munich naples nashville nevada norway orlando osaka paris philadelphia
		phoenix poland portugal prague rome russia salem scotland seattle seoul shanghai singapore spain
		stockholm sweden switzerland sydney taiwan texas thailand tokyo toronto turkey vancouver vegas venice
		vienna vietnam warsaw zurich
	`)
	for p := range strings.SplitSeq("new york|new york city|los angeles|las vegas|san francisco|san diego|hong kong|new orleans|"+
		"new jersey|new zealand|new mexico|costa rica|puerto rico|rio de janeiro|buenos aires|mexico city|south africa|"+
		"south beach|venice beach|palm springs|santa monica|santa barbara|beverly hills|cape town|tel aviv|united states|"+
		"united kingdom|key west|santa fe|el paso|san antonio|st petersburg|saint tropez|monte carlo", "|") {
		m[p] = true
	}
	return m
}()

// givenPlaces are first names too, so another word makes them a name.
var givenPlaces = wordSet(`asia brooklyn chicago china dallas denver florence florida geneva havana holland india ireland
	kenya london madrid malibu miami milan paris phoenix roma salem savannah sydney vegas venice vienna`)

var thingWords = wordSet(`
	academy adventure affair afternoon agency agent airport apartment archive archives art attic auction audition
	auditions balcony bank barn basement bet bloopers boat book box break bus business cafe camp campus card castle
	challenge chance check city class club coffee cottage country court cruise date day days deal delivery desert
	diaries diary dinner door drive elevator escape evening factory farm favor festival field files fire flight
	forest friday garage garden gift guest hall hallway heat highlights holidays home hour house household hunt
	interviews island job journey keys lake late lesson lessons library lights living lunch market meeting
	memories mission monday moon morning motel mountain movie museum music neighborhood neighbour night nights
	ocean outtakes package paradise park pie pizza place plan planet present project promise promotion rental
	report rescue ride river road routine rules sale saturday school sea search season secrets service session
	sessions shift ship signs sky snow spa space special spring star station storm stories street sunday
	sunrise sunset surf swim taxi test theater ticket time tour tower town trip truck truth tuesday
	thursday university vacation village visit water weather wednesday week weekend wine winner work world yacht year zoo
	double fresh hidden lonely lost old perfect private quick rainy real red dark rich same special stolen
	strange sunny unexpected warm wild wrong
`)

// noteWords in a leading bracket say something about the release.
var noteWords = wordSet(`
	leak leaks leaked uncut unrated uncensored censored decensored pack packs part parts pt season seasons batch volume
	volumes vol episode episodes ep disc disk cd dvd set sets collection complete compilation extended extras remaster
	remastered restored restoration upscale upscaled upscales enhanced interpolated ai fixed fix repack rerip proper
	update updated reupload sub subs subbed subtitle subtitles subtitled dub dubbed dubs multi hardsub hardsubs softsubs
	january february march april may june july august september october november december jan feb mar apr jun jul aug
	sep sept oct nov dec trailer teaser preview sample bonus vip final edition
	jav amwf
`)

// noteHelpers only accompany noteWords.
var noteHelpers = wordSet(`
	english spanish french german italian japanese chinese korean russian polish portuguese dutch czech eng esp
	the a of and with in to new no version cut full mega 1st 2nd 3rd first second
`)

// functionWords occur in titles, and hardly in names.
var functionWords = wordSet(`
	a an and the of in on at by with without for to from into onto my your our his her their its
	he she it we you they i me him us them is are was were be been am do does did has have had gets
	get got not no yes but or if when while how why what who where this that these those so too
	very all every some any more most off out up down over under after before again back vs meets
	takes makes needs wants loves helps gives turns lets can cant dont wont will im its
	part vol volume episode ep season scene chapter
`)

// strongTech words name an encoding, weakTech words only accompany them.
var (
	strongTechRE = lazyre.New(`(?i)^(?:\d{3,4}[pi](?:\d{2,3})?|\d{3,4}p?x\d{3,4}p?|[2-8]k|uhd|fhd|hd|sd|qhd|hdr(?:10)?|sdr|\d{2,3}fps|` +
		`[hx]\.?26[456]|hevc|avc|av1|vp9|xvid|divx|wmv\d?|mp4|m4v|mkv|avi|mov|flv|webm|mpe?g\d?|aac|ac3|mp3|flac|10bit|8bit|` +
		`web-?dl|webdl|web-?rip|dvdrip|bdrip|brrip|bluray|remux|hls|re-?encoded?|upscaled?|vr180|sbs|vr2normal|fisheye\d*|mkx200)$`)
	releaseRE = lazyre.New(`(?i)^([hx]\.?26[45]|mp4|wmv|mkv|\d{3,4}p|[48]k|hevc|av1|xxx)-[a-z0-9]+(?:\[[^\]]*\])?$`)
	weakTech  = wordSet(`
		ultra full original file quality high higher bitrate bit video vertical horizontal web dl rip
		hq fps frames vr oculus rift vive quest go gear psvr version source encode reencode re encoded
		remaster format software cbr vbr crf 180 180° 360 360° xxx resolution size and or
	`)
	encodeTagWords = wordSet(`
		reencode encoded hevc bitrate upscale upscaled upscaling fps bit watermark uploader
		siterip megapack 264 265 oculus passthrough
	`)
	encodeTags = map[string]bool{
		"original file": true, "mega pack": true, "full hd": true, "ultra hd": true, "4k ultra hd": true,
		"high quality": true, "split scenes": true, "web dl": true, "picset": true, "images": true, "compressed": true,
		"freeleech": true, "ppv": true, "remux": true, "8k vr": true, "4k vr": true, "vr": true,
	}
)

var upscaleRE = lazyre.New(`\b(?:up ?s?cal\w*|ai enhanced|ai|interpolated)\b`)

var siteRE = lazyre.New(`(?i)^(?:www[. ])?([\p{L}\p{N}][\p{L}\p{N}. -]*?)(?: (?:com|net|org)|\.(?:com|net|org|xxx|tv|test|co\.uk|uk|nl|pl|cz|de|ru|fr|eu|jp|co|cc|biz|info))\.?$`)

// dateTagRE matches "2026", "2020s", "2026.11" and "2026.11.30".
var dateTagRE = lazyre.New(`^(?:19|20)\d\d(?:s|[. -]\d{1,2}){0,2}$`)

var resolutionTagRE = lazyre.New(`(?i)^\d{3,4}(?:p\w*|x\d{3,4}\w?)\b`)

// isTech reports whether s only describes the encoding. With loose, words such
// as "vertical video" suffice.
func isTech(s string, loose bool) bool {
	strong, words := false, 0
	for w := range strings.FieldsFuncSeq(s, func(r rune) bool { return strings.ContainsRune(" ,/|+&()[]~", r) }) {
		words++
		w = strings.ToLower(strings.Trim(w, ".-_*:"))
		switch {
		case w == "":
		case strongTechRE.MatchString(w) || releaseRE.MatchString(w):
			strong = true
		case weakTech[w]:
		case strings.Trim(w, "0123456789.") == "" && len(w) <= 5:
		case hyphenTech(w):
			strong = true
		default:
			return false
		}
	}
	return words > 0 && (strong || loose && strings.ContainsFunc(s, isLetter))
}

func hyphenTech(w string) bool {
	if !strings.Contains(w, "-") {
		return false
	}
	for part := range strings.SplitSeq(w, "-") {
		if !strongTechRE.MatchString(part) && !weakTech[part] {
			return false
		}
	}
	return true
}
