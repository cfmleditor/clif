package route

import (
	"slices"
	"strings"
)

// uncountables and irregulars are Wheels' defaults (events/init/orm.cfm).
var uncountables = strings.Split("advice,air,blood,deer,equipment,fish,food,furniture,garbage,graffiti,grass,homework,"+
	"housework,information,knowledge,luggage,mathematics,meat,milk,money,music,pollution,research,rice,sand,series,sheep,"+
	"soap,software,species,sugar,traffic,transportation,travel,trash,water,feedback", ",")

// irregulars are each singular and its plural.
var irregulars = [][2]string{
	{"child", "children"},
	{"foot", "feet"},
	{"man", "men"},
	{"move", "moves"},
	{"person", "people"},
	{"sex", "sexes"},
	{"tooth", "teeth"},
	{"woman", "women"},
}

// An inflection rewrites a word that ends in one of endings: its last cut
// letters become with.
type inflection struct {
	endings string // separated by spaces
	cut     int
	with    string
	whole   bool // the ending is the whole word
}

// singulars and plurals are the rules of Wheels' $singularizeOrPluralize, in
// its order: the first that matches is the one.
var singulars = []inflection{
	{endings: "quizzes", cut: 3},
	{endings: "matrices", cut: 3, with: "x"},
	{endings: "vertices indices", cut: 4, with: "ex"},
	{endings: "oxen", cut: 2, whole: true},
	{endings: "aliases statuses", cut: 2},
	{endings: "octopi viri", cut: 1, with: "us"},
	{endings: "crises axes testes", cut: 2, with: "is"},
	{endings: "shoes", cut: 1},
	{endings: "oes buses", cut: 2},
	{endings: "mice lice", cut: 3, with: "ouse"},
	{endings: "xes ches sses shes", cut: 2},
	{endings: "movies", cut: 1},
	{endings: "series"},
	{endings: "quies", cut: 3, with: "y"},
	{endings: "aies eies iies oies uies yies", cut: 1},
	{endings: "ies", cut: 3, with: "y"},
	{endings: "lves rves", cut: 3, with: "f"},
	{endings: "tives hives", cut: 1},
	{endings: "ves", cut: 3, with: "fe"},
	{endings: "analyses bases diagnoses parentheses prognoses synopses theses", cut: 2, with: "is"},
	{endings: "ta ia", cut: 1, with: "um"},
	{endings: "news ss"},
	{endings: "s", cut: 1},
}

var plurals = []inflection{
	{endings: "quiz", with: "zes"},
	{endings: "ox", with: "en", whole: true},
	{endings: "mouse louse", cut: 4, with: "ice"},
	{endings: "matrix vertix indix ex", cut: 2, with: "ices"},
	{endings: "x ch ss sh", with: "es"},
	{endings: "ay ey iy oy uy yy", with: "s"},
	{endings: "y", cut: 1, with: "ies"},
	{endings: "hive", with: "s"},
	{endings: "ffe", with: "s"},
	{endings: "fe", cut: 2, with: "ves"},
	{endings: "lf rf", cut: 1, with: "ves"},
	{endings: "sis", cut: 2, with: "es"},
	{endings: "tum ium", cut: 2, with: "a"},
	{endings: "buffalo tomato potato volcano hero", with: "es"},
	{endings: "bus", with: "es"},
	{endings: "alias status", with: "es"},
	{endings: "octopus virus", cut: 2, with: "i"},
	{endings: "axis testis", cut: 2, with: "es"},
	{endings: "s"},
	{endings: "", with: "s"},
}

// Singularize is the singular Wheels derives a name from: `user` of `users`,
// `blogPost` of `blogPosts`.
func Singularize(word string) string { return inflect(word, singulars, 1, 0) }

// Pluralize is the plural Wheels derives a name from.
func Pluralize(word string) string { return inflect(word, plurals, 0, 1) }

// inflect applies the first of rules to the last word of a camelCase name.
// An irregular one is replaced by its other form, at to in the pair.
func inflect(word string, rules []inflection, from, to int) string {
	at := len(word)
	for at > 0 && (word[at-1] < 'A' || word[at-1] > 'Z') {
		at--
	}

	at = max(0, at-1)
	last := strings.ToLower(word[at:])

	if slices.Contains(uncountables, last) {
		return word
	}

	for _, pair := range irregulars {
		if pair[from] == last {
			return word[:at] + pair[to]
		}

		if pair[to] == last {
			return word
		}
	}

	for i := range rules {
		rule := &rules[i]

		for ending := range strings.SplitSeq(rule.endings, " ") {
			if strings.HasSuffix(last, ending) && (!rule.whole || last == ending) {
				return word[:len(word)-rule.cut] + rule.with
			}
		}
	}

	return word
}

// hyphenize is the URL Wheels gives a name: `blog-posts` of `blogPosts`.
func hyphenize(name string) string {
	var b strings.Builder

	upper := func(i int) bool { return name[i] >= 'A' && name[i] <= 'Z' }
	lower := func(i int) bool { return name[i] >= 'a' && name[i] <= 'z' }

	for i := range len(name) {
		if i > 0 && upper(i) && (lower(i-1) || i+1 < len(name) && lower(i+1)) {
			b.WriteByte('-')
		}

		b.WriteByte(name[i])
	}

	return strings.ToLower(b.String())
}
