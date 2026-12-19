// Package labgroups assigns a lab result to the logical groups a person
// thinks in — complete blood count, blood chemistry, urinalysis, lipid
// profile, infections, … — so a UI can show results by group instead of one
// long list.
//
// A result may belong to SEVERAL groups: total cholesterol is printed in a
// chemistry panel and is also part of the lipid profile; glucose is both
// chemistry and glycaemia. Groups are therefore derived at read time from
// the result itself and never stored: nothing is persisted per row, so the
// dictionary below can grow or be corrected and every past result regroups
// without a migration.
//
// Inputs are the indicator name, the specimen (when the document grouped by
// it) and the source document's title. The title matters because a handful
// of names are genuinely ambiguous — "Лейкоциты", "Эритроциты", "Белок",
// "Глюкоза" occur in both a blood count and a urinalysis. They count as
// urinalysis only when the name or the document says "urine"; otherwise
// blood. Generic titles ("Лабораторное исследование") carry no such signal,
// so a bare ambiguous name there falls back to blood (known limitation).
//
// Matching is by regular expression over the lower-cased name, ё folded to
// е. Names the dictionary does not know land in Other — visible, never
// dropped. The dictionary was seeded from the indicator names observed in
// the deployed database (2026-12-19), not from a reference standard.
package labgroups

import (
	"regexp"
	"strings"
)

// Group identifiers: the stable API values clients localise.
const (
	CBC          = "cbc"          // общий (клинический) анализ крови
	Biochemistry = "biochemistry" // биохимия крови
	Lipid        = "lipid"        // липидный профиль
	Glucose      = "glucose"      // глюкоза, HbA1c, ПТТГ
	Urinalysis   = "urinalysis"   // общий анализ мочи
	Infections   = "infections"   // ВИЧ, гепатиты, сифилис, ТОРЧ, COVID…
	Microbiology = "microbiology" // мазки, бак. посевы
	Coagulation  = "coagulation"  // коагулограмма
	Hormones     = "hormones"     // щитовидная железа и др.
	BloodGroup   = "blood_group"  // группа крови, резус, антитела
	Other        = "other"
)

// All lists the group ids in display order; Other is last.
var All = []string{CBC, Biochemistry, Lipid, Glucose, Urinalysis, Infections, Microbiology, Coagulation, Hormones, BloodGroup, Other}

// wordBoundary stands in for \b, which in Go's RE2 is ASCII-only and never
// matches next to Cyrillic. It consumes the neighbouring character, which is
// fine here: patterns only test whether a name matches, never extract text.
const wordBoundary = `(?:^|$|[^\p{L}\p{N}_])`

func re(pattern string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)` + strings.ReplaceAll(pattern, `\b`, wordBoundary))
}

var (
	// Smear/culture rows: "Уретра - Лейкоциты", flora, pathogens, cultures.
	microbiologyName = re(`^(уретра|цервикальный канал|задний свод влагалища)\b|бактериальная флора|коккобациллярн|candida|грибы рода|trichomonas|corynebacterium|leptothrix|mobiluncus|lactobacillus|enterococcus|staphylococcus|streptococcus|str\. ?agalactiae|гарднерелл|диплококк|энтеробактер|неферментирующ|ключевые клетки`)
	microbiologyDoc  = re(`бак\. ?посев|мазок|отделяемого мочеполовых`)

	bloodGroupName = re(`групп[аы] кр|^группа кр\.|^резус|rh-принадлежность|rh[ -]фактор|алл\. ант|^гр\. в отд|антиэритроцитарн|кумбс`)

	// Names that only ever occur in a urinalysis.
	urineOnlyName = re(`цилиндр|кетон|нитрит|уробилин|относительная плотность|отн плотн|удельный вес|кристаллы|^соли$|эпителий|эпит\. |клетки (не)?плоского|прозр|^цвет|^реакция|сперм|скопления лейкоцитов|общее количество клеток|^анализ мочи|^оаэ$|^бактерии$|^слизь$|^дрожж|в моче|мочи$|эритроциты, гемоглобин`)
	// Names shared with blood tests: urinalysis only in a urine context.
	urineAmbiguousName = re(`^(лейкоциты|эритроциты|белок|глюкоза|билирубин|ph|слизь|бактерии|дрожж\w*( кл\w*)?|дрожжевидные клетки|грибы|кристаллы|пат\. ?цил\.?)\b`)
	urineContext       = re(`моч|\burine\b`)
	bloodSpecimen      = re(`кров|сыворот|плазм|\bblood\b`)

	cbcName = re(`лейкоцит|эритроцит|^гемоглобин$|^hgb$|гематокрит|^hct$|тромбоцит|^plt$|^wbc$|^rbc$|\bmc(v|h|hc)\b|средн\w* (сод|конц|объем)|rdw|pdw|mpv|p-lcr|тромбокрит|нейтрофил|нейтр п/я|нейтр с/я|лимфоцит|моноцит|эозинофил|базофил|\bnlr\b|^соэ|(микроскопия)`)

	glucoseName = re(`глюкоз|hba1c|гликирован|толерантност|variant ii`)

	lipidName        = re(`холестерин|лпвп|лпнп|триглицерид|атерогенн|липопротеин`)
	lipidInChem      = re(`холестерин|лпвп|лпнп|триглицерид`) // the rest of lipid is lipid-only
	coagulationName  = re(`ачтв|\bмно\b|\binr\b|протромбин|фибриноген|d-димер|д-димер|upd\.d`)
	hormonesName     = re(`^ттг|^т3|^т4|ат-тпо|кортизол|пролактин|эстрадиол|прогестерон|\bфсг\b|\bлг\b|тестостерон|гормон`)
	infectionsName   = re(`\bвич\b|hbsag|antihcv|\bhcv\b|гепатит|сифилис|treponema|токсоплазм|toxoplasma|цитомегаловирус|\bcmv\b|sars-cov|^virus [ab]$|герпес|краснух|хламид`)
	biochemistryName = re(`^алт$|^аст$|билирубин|общий белок|^белок( г/л)?$|альбумин|амилаз|гамма-глутамил|ггт|креатинин|мочевин|мочевая кислота|клубочковой|цистатин|кальци|калий|натри|^хлор|магни|фосфор|железо|ферритин|щелочная фосфатаза|лактатдегидрогеназа|лдг|креатинфосфокиназа|кфк|реактивн|\bcrp\b|ревматоидный|^фр$|антистрептолизин|гомоцистеин|витамин d|25-он|глюкоз`)
)

func normalize(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(strings.ToLower(s), "ё", "е"))
}

// For returns the groups of one lab result, in display order (the order of
// All), never empty: unknown names yield [Other].
func For(name, specimen, documentTitle string) []string {
	n, sp, title := normalize(name), normalize(specimen), normalize(documentTitle)
	full := strings.TrimSpace(sp + " " + n)

	// Exclusive families: a result is one of these or none, never mixed with
	// blood-test groups.
	if microbiologyName.MatchString(n) || microbiologyName.MatchString(full) || microbiologyDoc.MatchString(title) {
		return []string{Microbiology}
	}
	if bloodGroupName.MatchString(n) {
		return []string{BloodGroup}
	}
	// The specimen, when the document printed one, is the strongest signal:
	// "Моча" settles it for any name, "Кровь" overrules a urine-sounding
	// document title (a combined report). Without it the name, then the
	// title, decide.
	urineSpecimen := urineContext.MatchString(sp)
	inUrine := urineContext.MatchString(n) || urineSpecimen || (!bloodSpecimen.MatchString(sp) && urineContext.MatchString(title))
	if urineSpecimen || urineOnlyName.MatchString(n) || (inUrine && urineAmbiguousName.MatchString(n)) {
		return []string{Urinalysis}
	}

	set := map[string]bool{}
	if cbcName.MatchString(n) && !glucoseName.MatchString(n) {
		set[CBC] = true
	}
	if glucoseName.MatchString(n) {
		set[Glucose] = true
	}
	if lipidName.MatchString(n) {
		set[Lipid] = true
		if lipidInChem.MatchString(n) {
			set[Biochemistry] = true
		}
	}
	if coagulationName.MatchString(n) {
		set[Coagulation] = true
	}
	if hormonesName.MatchString(n) {
		set[Hormones] = true
	}
	if infectionsName.MatchString(n) {
		set[Infections] = true
	}
	// Chemistry: glycated haemoglobin is glycaemia, not chemistry; plain
	// glucose is both.
	if biochemistryName.MatchString(n) && !cbcName.MatchString(n) && !strings.Contains(n, "гликирован") && !strings.Contains(n, "hba1c") && !strings.Contains(n, "толерантност") {
		set[Biochemistry] = true
	}

	var groups []string
	for _, g := range All {
		if set[g] {
			groups = append(groups, g)
		}
	}
	if len(groups) == 0 {
		return []string{Other}
	}
	return groups
}
