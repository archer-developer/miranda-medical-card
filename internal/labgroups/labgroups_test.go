package labgroups

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Names are taken from the deployed database's real indicators.
func TestFor(t *testing.T) {
	const (
		oak     = `Клинический анализ крови — ИНВИТРО`
		oam     = `Общий анализ мочи с автоматической микроскопией осадка — EVA CLINIC`
		generic = `Лабораторное исследование — Хеликс`
	)
	tests := []struct {
		name, specimen, title string
		want                  []string
	}{
		{"Лейкоциты", "", oak, []string{CBC}},
		{"Гемоглобин", "", oak, []string{CBC}},
		{"Базофилы, абс.", "", oak, []string{CBC}},
		{"RDW-CV", "", oak, []string{CBC}},
		{"СОЭ", "", oak, []string{CBC}},
		{"Лейкоциты", "", oam, []string{Urinalysis}}, // ambiguous name, urine document
		{"Эритроциты", "", oam, []string{Urinalysis}},
		{"Белок", "", oam, []string{Urinalysis}},
		{"Белок", "", "Биохимический анализ крови", []string{Biochemistry}},
		{"Глюкоза мочи", "", generic, []string{Urinalysis}},
		{"Лейкоциты в моче", "", generic, []string{Urinalysis}},
		{"Гиалиновые цилиндры", "", generic, []string{Urinalysis}},
		{"Относительная плотность", "", generic, []string{Urinalysis}},
		{"Нитриты", "", generic, []string{Urinalysis}},
		{"Холестерин", "", "Липидный профиль", []string{Biochemistry, Lipid}},
		{"Холестерин-ЛПНП", "", generic, []string{Biochemistry, Lipid}},
		{"Коэффициент атерогенности", "", generic, []string{Lipid}},
		{"Липопротеин (a)", "", generic, []string{Lipid}},
		{"Глюкоза", "", generic, []string{Biochemistry, Glucose}},
		{"Гликированный гемоглобин", "", generic, []string{Glucose}},
		{"HbA1c (гликированный Hb)", "", generic, []string{Glucose}},
		{"АЛТ", "", generic, []string{Biochemistry}},
		{"Билирубин общий", "", generic, []string{Biochemistry}},
		{"Ферритин", "", generic, []string{Biochemistry}},
		{"С-реактивный белок (CRP)", "", generic, []string{Biochemistry}},
		{"ТТГ", "", generic, []string{Hormones}},
		{"АТ-ТПО", "", generic, []string{Hormones}},
		{"АЧТВ", "", generic, []string{Coagulation}},
		{"МНО (INR)", "", generic, []string{Coagulation}},
		{"D-димер", "", generic, []string{Coagulation}},
		{"ВИЧ 1/2 (антитела и антиген p24)", "", generic, []string{Infections}},
		{"HBsAg (поверхностный антиген вируса гепатита B, качеств.)", "", generic, []string{Infections}},
		{"Цитомегаловирус, IgG", "", generic, []string{Infections}},
		{"Сифилис, суммарные антитела к Treponema pallidum (ИФА, качеств. опр.)", "", generic, []string{Infections}},
		{"ГРУППА КРОВИ", "", generic, []string{BloodGroup}},
		{"Резус", "", generic, []string{BloodGroup}},
		{"Rh-принадлежность", "", generic, []string{BloodGroup}},
		{"Уретра - Лейкоциты", "", generic, []string{Microbiology}},
		{"Лейкоциты", "Цервикальный канал", generic, []string{Microbiology}},
		{"Задний свод влагалища - Слизь", "", generic, []string{Microbiology}},
		{"Str. Agalactiae", "", "Бак. посев на стрептококк", []string{Microbiology}},
		{"Пероральный тест толерантности к глюкозе (60 минут)", "", generic, []string{Glucose}},
		{"Средн. сод. гемоглобина в эр-те (MCH)", "", generic, []string{CBC}},
		{"Гр. в отд.", "Кровь", generic, []string{BloodGroup}},
		{"Бактерии", "", generic, []string{Urinalysis}},
		{"Лейкоциты", "Моча", generic, []string{Urinalysis}}, // specimen decides even under a generic title
		{"Pro-BNP", "Моча", generic, []string{Urinalysis}},   // …for any name
		{"Лейкоциты", "Кровь", oam, []string{CBC}},           // blood specimen overrules a urine title
		{"Что-то совсем новое", "", generic, []string{Other}},
	}
	for _, tc := range tests {
		t.Run(tc.name+"|"+tc.specimen, func(t *testing.T) {
			assert.Equal(t, tc.want, For(tc.name, tc.specimen, tc.title))
		})
	}
}

func TestFor_NeverEmpty(t *testing.T) {
	assert.Equal(t, []string{Other}, For("", "", ""))
}
