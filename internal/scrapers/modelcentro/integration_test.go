//go:build integration

package modelcentro

import (
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

func TestLiveThejerkygirls(t *testing.T) {
	url := "https://thejerkygirls.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "thejerkygirls" {
		t.Fatalf("expected thejerkygirls, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveMugurporn(t *testing.T) {
	url := "https://mugursworld.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "mugurporn" {
		t.Fatalf("expected mugurporn, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveBrookelynnebriar(t *testing.T) {
	url := "https://brookelynnebriar.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "brookelynnebriar" {
		t.Fatalf("expected brookelynnebriar, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveKinkyrubberworld(t *testing.T) {
	url := "https://www.kinkyrubberworld.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "kinkyrubberworld" {
		t.Fatalf("expected kinkyrubberworld, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveNaughtylada(t *testing.T) {
	url := "https://naughty-lada.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "naughtylada" {
		t.Fatalf("expected naughtylada, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveGoddessdiane(t *testing.T) {
	url := "https://goddessdiane.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "goddessdiane" {
		t.Fatalf("expected goddessdiane, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveNewSites(t *testing.T) {
	for _, id := range []string{
		"aussiefellatioqueens", "arabellesplayground", "samantalily", "jenysmith", "rebeccalordproductions",
	} {
		id := id
		t.Run(id, func(t *testing.T) {
			var domain string
			for _, c := range sites {
				if c.SiteID == id {
					domain = c.Domain
				}
			}
			url := "https://" + domain + "/videos"
			s, err := scraper.ForURL(url)
			if err != nil {
				t.Fatalf("no scraper matched %s: %v", url, err)
			}
			testutil.RunLiveScrape(t, s, url, 2)
		})
	}
}

func TestLivePeghim(t *testing.T) {
	url := "https://peghim.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "peghim" {
		t.Fatalf("expected peghim, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveLilcandy(t *testing.T) {
	url := "https://lilcandy.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "lilcandy" {
		t.Fatalf("expected lilcandy, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 3)
}

func TestLiveLonelymeow(t *testing.T) {
	url := "https://lonelymeow.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "lonelymeow" {
		t.Fatalf("expected lonelymeow, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 3)
}

func TestLiveFallinlovia(t *testing.T) {
	url := "https://fallinlovia.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "fallinlovia" {
		t.Fatalf("expected fallinlovia, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 3)
}

func TestLiveCandymay(t *testing.T) {
	url := "https://candymay.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "candymay" {
		t.Fatalf("expected candymay, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 3)
}

func TestLivePsychohenessy(t *testing.T) {
	url := "https://psychohenessy.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "psychohenessy" {
		t.Fatalf("expected psychohenessy, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 3)
}

func TestLiveAnnaClaireClouds(t *testing.T) {
	url := "https://annaclaireclouds.site/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "annaclaireclouds" {
		t.Fatalf("expected annaclaireclouds, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveJerkOffWithMe(t *testing.T) {
	url := "https://jerkoffwithme.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "jerkoffwithme" {
		t.Fatalf("expected jerkoffwithme, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveGetYourKneesDirty(t *testing.T) {
	url := "https://getyourkneesdirty.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "getyourkneesdirty" {
		t.Fatalf("expected getyourkneesdirty, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveOopsmodels(t *testing.T) {
	url := "https://oopsmodels.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "oopsmodels" {
		t.Fatalf("expected oopsmodels, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveElouisePlease(t *testing.T) {
	url := "https://elouiseplease.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "elouiseplease" {
		t.Fatalf("expected elouiseplease, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveMelenaMariaRya(t *testing.T) {
	url := "https://melenamariarya.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "melenamariarya" {
		t.Fatalf("expected melenamariarya, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveMollyPills(t *testing.T) {
	url := "https://puremolly.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "mollypills" {
		t.Fatalf("expected mollypills, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveChrisCardioXXX(t *testing.T) {
	url := "https://chriscardioxxx.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "chriscardioxxx" {
		t.Fatalf("expected chriscardioxxx, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveVinaSkyXXX(t *testing.T) {
	url := "https://vinaskyxxx.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "vinaskyxxx" {
		t.Fatalf("expected vinaskyxxx, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveArinnaCum(t *testing.T) {
	url := "https://arinna-cum.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "arinnacum" {
		t.Fatalf("expected arinnacum, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveRealAgent(t *testing.T) {
	url := "https://realagent.xxx/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "realagent" {
		t.Fatalf("expected realagent, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 3)
}

func TestLiveAntonioclemens(t *testing.T) {
	url := "https://antonioclemens.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "antonioclemens" {
		t.Fatalf("expected antonioclemens, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveClubmaseratixxx(t *testing.T) {
	url := "https://clubmaseratixxx.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "clubmaseratixxx" {
		t.Fatalf("expected clubmaseratixxx, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveGirlsgonewireless(t *testing.T) {
	url := "https://girlsgonewirelesss.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "girlsgonewireless" {
		t.Fatalf("expected girlsgonewireless, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveNancyace(t *testing.T) {
	url := "https://nancyace.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "nancyace" {
		t.Fatalf("expected nancyace, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveCospimps(t *testing.T) {
	url := "https://cospimps.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "cospimps" {
		t.Fatalf("expected cospimps, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveThepetiteprofessorxxx(t *testing.T) {
	url := "https://thepetiteprofessorxxx.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "thepetiteprofessorxxx" {
		t.Fatalf("expected thepetiteprofessorxxx, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveSlobjobz(t *testing.T) {
	url := "https://slobjobz.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "slobjobz" {
		t.Fatalf("expected slobjobz, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveSirenafox(t *testing.T) {
	url := "https://sirenafox.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "sirenafox" {
		t.Fatalf("expected sirenafox, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveDarkwetdreemz(t *testing.T) {
	url := "https://darkwetdreemz.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "darkwetdreemz" {
		t.Fatalf("expected darkwetdreemz, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveXxxotikangelz(t *testing.T) {
	url := "https://xxxotikangelzent.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "xxxotikangelz" {
		t.Fatalf("expected xxxotikangelz, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveHektekdesires(t *testing.T) {
	url := "https://hektekdesires.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "hektekdesires" {
		t.Fatalf("expected hektekdesires, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveMissraquel(t *testing.T) {
	url := "https://missraquel.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "missraquel" {
		t.Fatalf("expected missraquel, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveKatyaclover(t *testing.T) {
	url := "https://katya-clover.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "katyaclover" {
		t.Fatalf("expected katyaclover, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveAvgguyporn(t *testing.T) {
	url := "https://avgguyporn.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "avgguyporn" {
		t.Fatalf("expected avgguyporn, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveBrandonleeharrington(t *testing.T) {
	url := "https://brandonlh.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "brandonleeharrington" {
		t.Fatalf("expected brandonleeharrington, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLivePelonasquirterqueen(t *testing.T) {
	url := "https://pelonasquirterqueen.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "pelonasquirterqueen" {
		t.Fatalf("expected pelonasquirterqueen, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLivePovprofessor(t *testing.T) {
	url := "https://povprofessor.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "povprofessor" {
		t.Fatalf("expected povprofessor, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveWondershemale(t *testing.T) {
	url := "https://old.wondershemale.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "wondershemale" {
		t.Fatalf("expected wondershemale, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveDenudeart(t *testing.T) {
	url := "https://denudeart.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "denudeart" {
		t.Fatalf("expected denudeart, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveHansthehornygrandpa(t *testing.T) {
	url := "https://hansthehornygrandpa.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "hansthehornygrandpa" {
		t.Fatalf("expected hansthehornygrandpa, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveRexringo(t *testing.T) {
	url := "https://rexringoxxx.xxx/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "rexringo" {
		t.Fatalf("expected rexringo, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}

func TestLiveSamantha38g(t *testing.T) {
	url := "https://sam38g.com/videos"
	s, err := scraper.ForURL(url)
	if err != nil {
		t.Fatalf("no scraper matched %s: %v", url, err)
	}
	if s.ID() != "samantha38g" {
		t.Fatalf("expected samantha38g, got %s", s.ID())
	}
	testutil.RunLiveScrape(t, s, url, 2)
}
