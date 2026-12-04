package modelcentro

import (
	"fmt"
	"strings"

	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/internal/scrapers/modelcentroutil"
	"github.com/Anastylosis/FSS/scraper"
)

type siteConfig struct {
	SiteID     string
	Domain     string
	StudioName string
	Performers []string // solo-performer sites
	// Aliases are extra domains that redirect to Domain. Requests still go to
	// Domain; these only widen URL matching so a redirecting domain a user
	// pastes still resolves to this scraper.
	Aliases []string
}

var sites = []siteConfig{
	{"backalleytoonz", "backalleytoonzonline.com", "Backalley Toonz", nil, nil},
	{"bigjohnnyxxx", "bigjohnnyxxx.com", "Big Johnny XXX", nil, nil},
	{"blackmoneyerotica", "blackmoneyerotica.com", "Black Money Erotica", nil, nil},
	{"blackpynk", "blackpynk.com", "Black Pynk", nil, nil},
	{"brookelynnebriar", "brookelynnebriar.com", "Brookelynne Briar", []string{"Brookelynne Briar"}, nil},
	{"citygirlz", "sallydangeloxxx.com", "City Girlz", nil, nil},
	{"cumtrainer", "cumtrainer.com", "Cum Trainer", nil, nil},
	{"facialcasting", "facialcasting.com", "Facial Casting", nil, nil},
	{"glamourbunnies", "glamourbunnies.com", "Glamour Bunnies", nil, nil},
	// The domain is the only place "Goddess Diane" appears; the site itself
	// brands as Diane Andrews throughout, which is also its StashDB name.
	{"goddessdiane", "goddessdiane.com", "Diane Andrews", []string{"Diane Andrews"}, nil},
	{"lisariveraxo", "lisariveraxo.com", "Lisa Rivera XO", []string{"Lisa Rivera"}, nil},
	{"krisskiss", "krisskiss.com", "KrissKiss", nil, nil},
	{"monstermalesprod", "monstermalesprod.com", "Monster Males", nil, nil},
	{"mugurporn", "mugursworld.com", "Mugur Porn", nil, []string{"mugurporn.com"}},
	{"naughtycolombia", "naughtycolombia.com", "Naughty Colombia", nil, nil},
	{"nerdsofporn", "nerdsofporn.com", "Nerds of Porn", nil, nil},
	{"niksindian", "niksindian.com", "Niks Indian", nil, nil},
	{"peccatriciproduzioni", "peccatriciproduzioni.com", "Peccatrici Produzioni", nil, nil},
	{"pennybarber", "pennybarber.com", "Penny Barber", []string{"Penny Barber"}, nil},
	{"peghim", "peghim.com", "Peg Him", nil, nil},
	{"pervsmilfsnteens", "pervsmilfsnteens.com", "Pervs MILFs n Teens", nil, nil},
	{"porntugal", "porntugal.com", "Porntugal", nil, nil},
	{"pvgirls", "pvgirls.com", "Porn Valley Girls", nil, nil},
	{"ricporter", "ricporter.tv", "Ric Porter", nil, nil},
	{"sexyninarivera", "sexyninarivera.com", "Sexy Nina Rivera", []string{"Nina Rivera"}, nil},
	{"sukmydick", "sukmydick.com", "Suk My Dick", nil, nil},
	{"thejerkygirls", "thejerkygirls.com", "The Jerky Girls", nil, nil},
	{"thiccvision", "thiccvision.com", "Thicc Vision", nil, nil},
	{"thicq", "thicq.com", "THICQ", nil, nil},
	{"throatwars", "throatwars.com", "Throat Wars", nil, nil},
	{"wetwetgirls", "wetwetgirls.com", "Wet Wet Girls", nil, nil},
	{"yungdumbsluts", "yungdumbsluts.com", "Yung Dumb Sluts", nil, nil},
	{"rosellaextrem", "rosella-extrem.com", "RosellaExtrem", nil, nil},
	{"thelionxxx", "thelionxxx.com", "The Lion XXX", nil, nil},
	{"kinkyrubberworld", "kinkyrubberworld.com", "Kinky Rubber World", []string{"Latex Lara"}, nil},
	{"naughtylada", "naughty-lada.com", "Naughty Lada", []string{"Naughty Lada"}, []string{"naughtylada.com"}},
	{"aussiefellatioqueens", "aussiefellatioqueens.com", "Aussie Fellatio Queens", nil, nil},
	{"arabellesplayground", "arabellesplayground.com", "Arabelle's Playground", []string{"Arabelle Raphael"}, nil},
	{"samantalily", "samantalily.xxx", "Samanta Lily", []string{"Samanta Lily"}, nil},
	{"jenysmith", "jenysmith.net", "Jeny Smith", []string{"Jeny Smith"}, nil},
	{"rebeccalordproductions", "rebeccalordproductions.com", "Rebecca Lord Productions", nil, nil},
	{"lilcandy", "lilcandy.com", "LilCandy", []string{"LilCandy"}, nil},
	{"lonelymeow", "lonelymeow.com", "LonelyMeow", []string{"LonelyMeow"}, nil},
	{"fallinlovia", "fallinlovia.com", "Fall In Lovia", nil, nil},
	{"candymay", "candymay.com", "Candy May", []string{"Candy May"}, nil},
	{"psychohenessy", "psychohenessy.com", "Henessy", []string{"Henessy"}, nil},
	{"getyourkneesdirty", "getyourkneesdirty.com", "Get Your Knees Dirty", nil, nil},
	{"jerkoffwithme", "jerkoffwithme.com", "Jerk Off With Me", nil, nil},
	{"oopsmodels", "oopsmodels.com", "oopsmodels", nil, nil},
	{"elouiseplease", "elouiseplease.com", "Elouise Please", []string{"Elouise Please"}, nil},
	{"annaclaireclouds", "annaclaireclouds.site", "Anna Claire Clouds", []string{"Anna Claire Clouds"}, nil},
	{"melenamariarya", "melenamariarya.com", "Melena Maria Rya", []string{"Melena Maria Rya"}, nil},
	{"mollypills", "puremolly.com", "Molly Pills", nil, nil},
	{"chriscardioxxx", "chriscardioxxx.com", "ChrisCardioXXX", nil, nil},
	{"vinaskyxxx", "vinaskyxxx.com", "VinaSkyXXX", nil, nil},
	{"arinnacum", "arinna-cum.com", "Arinna Cum", []string{"Arinna Cum"}, nil},
	{"realagent", "realagent.xxx", "Real Agent", nil, nil},
	{"antonioclemens", "antonioclemens.com", "Antonio Clemens", nil, nil},
	{"clubmaseratixxx", "clubmaseratixxx.com", "Club Maserati XXX", nil, nil},
	{"girlsgonewireless", "girlsgonewirelesss.com", "Girls Gone Wireless", nil, nil},
	{"nancyace", "nancyace.com", "Nancy Ace", []string{"Nancy Ace"}, nil},
	{"cospimps", "cospimps.com", "Cospimps", nil, nil},
	{"thepetiteprofessorxxx", "thepetiteprofessorxxx.com", "Petite Professor XXX", nil, nil},
	{"slobjobz", "slobjobz.com", "Slob Jobz", nil, nil},
	{"sirenafox", "sirenafox.com", "Sirena Fox", []string{"Sirena Fox"}, nil},
	{"darkwetdreemz", "darkwetdreemz.com", "DarkWetDreemz", nil, nil},
	{"xxxotikangelz", "xxxotikangelzent.com", "xXxOTIK ANGELZ", nil, nil},
	{"hektekdesires", "hektekdesires.com", "Hektek Desires", nil, nil},
	{"missraquel", "missraquel.com", "Miss Raquel", []string{"Miss Raquel"}, nil},
	{"katyaclover", "katya-clover.com", "Katya Clover", []string{"Katya Clover"}, nil},
	{"avgguyporn", "avgguyporn.com", "AVGGUYPORN", nil, nil},
	{"brandonleeharrington", "brandonlh.com", "Brandon Lee Harrington", nil, nil},
	{"pelonasquirterqueen", "pelonasquirterqueen.com", "Pelona Squirter Queen", nil, nil},
	{"povprofessor", "povprofessor.com", "POV Professor", nil, nil},
	{"wondershemale", "old.wondershemale.com", "WonderShemale", nil, nil},
	{"denudeart", "denudeart.com", "DenudeArt", nil, nil},
	{"hansthehornygrandpa", "hansthehornygrandpa.com", "Hans The Horny Grandpa", nil, nil},
	{"rexringo", "rexringoxxx.xxx", "Rex Ringo", nil, nil},
	{"samantha38g", "sam38g.com", "Samantha 38G", []string{"Samantha 38G"}, nil},
}

// matchReFor accepts the site's own domain plus any alias that redirects to it.
func matchReFor(cfg siteConfig) *lazyre.Regexp {
	domains := append([]string{cfg.Domain}, cfg.Aliases...)
	for i, d := range domains {
		domains[i] = strings.ReplaceAll(d, ".", `\.`)
	}
	return lazyre.New(fmt.Sprintf(`^https?://(?:www\.)?(?:%s)(?:/videos)?/?(?:\?.*)?$`, strings.Join(domains, "|")))
}

type siteScraper struct {
	*modelcentroutil.Scraper
	matchRe *lazyre.Regexp
}

var _ scraper.StudioScraper = (*siteScraper)(nil)

func (s *siteScraper) MatchesURL(u string) bool { return s.matchRe.MatchString(u) }

func init() {
	for _, cfg := range sites {
		s := &siteScraper{
			Scraper: modelcentroutil.New(modelcentroutil.SiteConfig{
				SiteID:     cfg.SiteID,
				SiteBase:   "https://" + cfg.Domain,
				StudioName: cfg.StudioName,
				Performers: cfg.Performers,
			}),
			matchRe: matchReFor(cfg),
		}
		scraper.Register(s)
	}
}
