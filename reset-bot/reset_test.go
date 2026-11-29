package main

import (
	"strings"
	"testing"
)

// Shapes observed live on 2026-08-20.
func newTestSnapshot() *WeeklySnapshot {
	return &WeeklySnapshot{
		SteelPath: &SteelPath{
			Expiry:        "2026-08-23T23:59:59.000Z",
			CurrentReward: &SteelPathReward{Name: "Zaw Riven Mod", Cost: 75},
		},
		Archimedea: []Archimedea{{
			TypeKey: "C T_ L A B",
			Expiry:  "2026-08-24T00:00:00.000Z",
			Missions: []ArchimedeaMission{
				{MissionType: "Alchemy", Faction: "Man in the Wall"},
			},
			PersonalModifiers: []ArchimedeaModifier{
				{Name: "Undersupplied", Description: "Max ammo reduced"},
				{Name: "Undersupplied", Description: "Max ammo reduced"},
			},
		}},
		Nightwave: &Nightwave{Season: 18, ActiveChallenges: []NightwaveChallenge{
			{Title: "Daily thing", Desc: "do it", IsDaily: true},
			{Title: "Mission Complete II", Desc: "Complete any 15 missions"},
			{Title: "Hydrolyst Hunter", Desc: "Kill an Eidolon", IsElite: true},
			{Title: "Season Weekly Collector", Desc: "[PH] Season Weekly Collector Desc"},
		}},
		Clan: &ClanInitiative{
			Week: 653, BonusRegion: "Sedna", Expiry: "2026-08-24T00:00:00.000Z",
			Rewards: []ClanReward{{PointThreshold: 500, ItemCount: 50,
				Reward: "/Lotus/StoreItems/Types/Restoratives/SyndicateTeamHealTotem"}},
		},
	}
}

// One digest per week: the key must be stable within a week and change across.
func TestPeriodKeyPrefersClanWeek(t *testing.T) {
	s := newTestSnapshot()
	if got := s.periodKey(); got != "week-653" {
		t.Errorf("periodKey = %q, want the clan week", got)
	}

	// Same week, second poll: unchanged, so nothing is reposted.
	if s.periodKey() != "week-653" {
		t.Error("key is not stable across polls")
	}

	s.Clan.Week = 654
	if s.periodKey() == "week-653" {
		t.Error("key did not change when the week did")
	}
}

// A dead clan endpoint must not stop the digest: the expiries are fallbacks.
func TestPeriodKeyFallsBack(t *testing.T) {
	s := newTestSnapshot()
	s.Clan = nil
	if got := s.periodKey(); !strings.HasPrefix(got, "steelpath-") {
		t.Errorf("periodKey = %q, want the steelPath fallback", got)
	}

	s.SteelPath = nil
	if got := s.periodKey(); !strings.HasPrefix(got, "archimedea-") {
		t.Errorf("periodKey = %q, want the archimedea fallback", got)
	}

	// Nothing left: an empty key means "do not post", never a bogus digest.
	s.Archimedea = nil
	if got := s.periodKey(); got != "" {
		t.Errorf("periodKey = %q with no source, want empty", got)
	}
}

func TestDigestRendersEverySection(t *testing.T) {
	body := (&ResetBot{config: &Config{}}).buildDigest(newTestSnapshot()).Description

	for _, want := range []string{
		"Teshin", "Zaw Riven Mod", "75",
		"Deep Archimedea", "Alchemy",
		"Nightwave", "Mission Complete II", "Hydrolyst Hunter",
		"semaine 653", "Sedna",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("digest is missing %q", want)
		}
	}

	if len(body) > 4096 {
		t.Errorf("description is %d chars, over Discord's limit", len(body))
	}
}

// The three data-quality quirks seen on the live payload.
func TestDigestCleansUpstreamQuirks(t *testing.T) {
	body := (&ResetBot{config: &Config{}}).buildDigest(newTestSnapshot()).Description

	if strings.Contains(body, "[PH]") {
		t.Error("an unfilled API placeholder reached the message")
	}
	if strings.Contains(body, "Season Weekly Collector") {
		t.Error("the placeholder challenge was not filtered out")
	}
	if n := strings.Count(body, "Undersupplied"); n != 1 {
		t.Errorf("duplicate modifier rendered %d times, want 1", n)
	}
	if strings.Contains(body, "SyndicateTeamHealTotem") {
		t.Error("raw CamelCase reward name leaked into the message")
	}
	if !strings.Contains(body, "Syndicate Team Heal Totem") {
		t.Error("reward name was not humanised")
	}
	if strings.Contains(body, "/Lotus/") {
		t.Error("internal item path leaked into the message")
	}
}

// A partial outage must still produce a digest, and say what is missing.
func TestDigestDegradesAndReportsFailures(t *testing.T) {
	s := newTestSnapshot()
	s.Nightwave = nil
	s.Archimedea = nil
	s.Failed = []string{"Nightwave", "Archimedea"}

	body := (&ResetBot{config: &Config{}}).buildDigest(s).Description

	if !strings.Contains(body, "Zaw Riven Mod") {
		t.Error("Teshin section lost because other sources failed")
	}
	if !strings.Contains(body, "Nightwave") || !strings.Contains(body, "Archimedea") {
		t.Errorf("failed sources not reported to the reader:\n%s", body)
	}
}

func TestNormaliseArchimedeaKey(t *testing.T) {
	cases := map[string]string{
		"C T_ L A B": "Deep Archimedea",
		"C T_ H E X": "Temporal Archimedea",
		"":           "Archimedea",
		"C T_ Z Z Z": "Archimedea CT_ZZZ", // unknown: shown, not guessed at
	}
	for in, want := range cases {
		if got := normaliseArchimedeaKey(in); got != want {
			t.Errorf("normaliseArchimedeaKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHumanise(t *testing.T) {
	cases := map[string]string{
		"SyndicateTeamHealTotem": "Syndicate Team Heal Totem",
		"PlatinumSpectre":        "Platinum Spectre",
		"Forma":                  "Forma",
		"":                       "",
	}
	for in, want := range cases {
		if got := humanise(in); got != want {
			t.Errorf("humanise(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCleanRewardName(t *testing.T) {
	if got := cleanRewardName("/Lotus/StoreItems/Types/Restoratives/Foo"); got != "Foo" {
		t.Errorf("cleanRewardName = %q, want Foo", got)
	}
	if got := cleanRewardName(""); got != "" {
		t.Errorf("cleanRewardName('') = %q, want empty", got)
	}
}

func TestSplitChallengesDropsDailies(t *testing.T) {
	weekly, elite := splitChallenges(newTestSnapshot().Nightwave.ActiveChallenges)

	if len(weekly) != 1 || weekly[0].Title != "Mission Complete II" {
		t.Errorf("weekly = %+v, want just the non-elite non-daily one", weekly)
	}
	if len(elite) != 1 || elite[0].Title != "Hydrolyst Hunter" {
		t.Errorf("elite = %+v", elite)
	}
}

func TestConfigValidate(t *testing.T) {
	if err := (&Config{PollInterval: 900}).validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	for _, bad := range []int{0, -1} {
		if err := (&Config{PollInterval: bad}).validate(); err == nil {
			t.Errorf("poll_interval=%d accepted, would panic time.NewTicker", bad)
		}
	}
}

// Rotation de l'eclat de Bird 3. Ancrage observe en jeu le 2026-08-22 :
// semaine 654 = Crimson.
//
// Piege rencontre ce jour-la : un premier relevé annoncait la semaine 653,
// valeur issue d'un worldstate **fige**. Ancrer dessus aurait decale la couleur
// d'un cran chaque semaine, sans que rien ne le detecte. La vraie semaine a ete
// reverifiee sur une source fraiche avant d'ancrer.
func TestRotationEclatArchonte(t *testing.T) {
	r := ShardRotation{AnchorWeek: 654, AnchorColor: "Crimson", Cycle: []string{"Crimson", "Amber", "Azure"}}

	cases := map[int]string{
		654: "Crimson", 655: "Amber", 656: "Azure",
		657: "Crimson", 660: "Crimson",
		653: "Azure", // semaine anterieure : le modulo doit rester positif
	}
	for week, want := range cases {
		got, err := r.colorFor(week)
		if err != nil {
			t.Fatalf("semaine %d: %v", week, err)
		}
		if got != want {
			t.Errorf("semaine %d = %q, attendu %q", week, got, want)
		}
	}
}

// Une configuration incoherente doit faire disparaitre la section, pas produire
// une couleur inventee.
func TestRotationInexploitableNAfficheRien(t *testing.T) {
	cases := []ShardRotation{
		{},
		{AnchorWeek: 654, AnchorColor: "Crimson"},
		{AnchorWeek: 654, AnchorColor: "Rouge", Cycle: []string{"Crimson", "Amber", "Azure"}},
	}
	for i, r := range cases {
		if _, err := r.colorFor(654); err == nil {
			t.Errorf("cas %d: une config incoherente doit produire une erreur", i)
		}
		bot := &ResetBot{config: &Config{ShardRotation: r}}
		if s := bot.renderShards(654, ""); s != "" {
			t.Errorf("cas %d: section rendue malgre la config invalide: %q", i, s)
		}
	}

	// Semaine inconnue (source degradee) : pas de section non plus.
	ok := ShardRotation{AnchorWeek: 654, AnchorColor: "Crimson", Cycle: []string{"Crimson", "Amber", "Azure"}}
	bot := &ResetBot{config: &Config{ShardRotation: ok}}
	if s := bot.renderShards(0, ""); s != "" {
		t.Errorf("semaine inconnue: section rendue: %q", s)
	}
}

// Correspondance boss -> eclat, fixe et documentee par le wiki.
// L'API renvoie « Archon Amar » et non « Amar » : la comparaison est en
// sous-chaine, ce changement de forme ayant deja casse le bot archon.
func TestEclatSelonLeBossDeLaChasse(t *testing.T) {
	cases := map[string]string{
		"Archon Amar": "Crimson", "Amar": "Crimson",
		"Archon Nira": "Amber", "Archon Boreal": "Azure",
		"": "", "Archon Inconnu": "",
	}
	for boss, want := range cases {
		if got := bossShard(boss); got != want {
			t.Errorf("bossShard(%q) = %q, attendu %q", boss, got, want)
		}
	}
}

// La section ne doit contenir que ce qui est reellement connu, et rester
// absente quand plus rien n'est hebdomadaire.
func TestSectionEclatsSelonCeQuiEstConnu(t *testing.T) {
	rot := ShardRotation{AnchorWeek: 654, AnchorColor: "Crimson", Cycle: []string{"Crimson", "Amber", "Azure"}}
	bot := &ResetBot{config: &Config{ShardRotation: rot}}

	full := bot.renderShards(654, "Archon Nira")
	for _, want := range []string{"Chasse aux Archontes", "Amber", "Bird 3", "Crimson", "Temporal Archimedea", "calculée"} {
		if !strings.Contains(full, want) {
			t.Errorf("section complete: %q manquant", want)
		}
	}

	// Sans boss, la ligne de chasse disparait mais Bird 3 reste.
	sansBoss := bot.renderShards(654, "")
	if strings.Contains(sansBoss, "Chasse aux Archontes") {
		t.Error("aucun boss connu: la ligne de chasse ne doit pas apparaitre")
	}
	if !strings.Contains(sansBoss, "Bird 3") {
		t.Error("Bird 3 doit rester affiche")
	}

	// Ni boss ni rotation : plus rien d'hebdomadaire, donc pas de section.
	vide := &ResetBot{config: &Config{}}
	if s := vide.renderShards(0, ""); s != "" {
		t.Errorf("section rendue sans aucune information vivante: %q", s)
	}
}
