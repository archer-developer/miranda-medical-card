# Diaper

> **Статус:** Draft
>
> **Раздел:** Domain
>
> **Версия:** 1.0
>
> **Связанные документы**
>
> - 02-user.md
> - 15-feeding.md
> - 18-sleep.md
> - ../mcp/11-journals.md
> - ../adr/013-diaper-and-sleep-journals.md

---

# 1. Назначение

Одна смена подгузника в журнале подгузников ребёнка. Журнал ведут родители — с правом записи в карту
ребёнка через `writable_with` (`02-user.md` §4). Как `Feeding`, это журнал: записи пишутся без LLM,
хранятся отдельно от Timeline, а итоги считает Knowledge Provider `diapers`
(`../adr/013-diaper-and-sleep-journals.md` §3.3).

---

# 2. Типы

| `type` | Что в подгузнике | Стул (`stoolColor`, `stoolConsistency`) |
|---|---|---|
| `wet` | только моча | нельзя |
| `dirty` | только стул | можно |
| `mixed` | моча и стул | можно |
| `dry` | проверили — пусто | нельзя |

`dry` — смена, которая была: она входит в «сколько раз меняли», а отсутствие записи — нет.

---

# 3. Поля

| Поле | Тип | Обязательно | Описание |
|------|-----|-------------|----------|
| `id` | string (`diap_...`) | ✅ | Идентификатор. |
| `userId` | string | ✅ | Чья карта — ребёнок. |
| `loggedBy` | string | ✅ | Кто записал — «кто менял». |
| `type` | enum | ✅ | §2. |
| `changedAt` | timestamp | ✅ | Время смены, с точностью до минуты; не в будущем. |
| `stoolColor` | enum | ❌ | `yellow` \| `green` \| `brown` \| `black` \| `red` \| `white`; только `dirty`/`mixed`. Пусто — не названо. |
| `stoolConsistency` | enum | ❌ | `liquid` \| `soft` \| `formed` \| `hard`; только `dirty`/`mixed`. Пусто — не названо. |
| `note` | text | ❌ | Всё, что не легло в поля (до 500 символов). |
| `loggedAt` | timestamp | ✅ | Момент записи. |

Таблица — `journal_diaper`.

---

# 4. Инварианты

- Поле стула у `wet`/`dry` — ошибка, а не молча проигнорированное значение.
- Цвет и консистенция — только из слов пользователя; «обычный стул» — пустые поля, а не `yellow`.
- Смена, совпадающая с существующей по минуте, типу, цвету и консистенции, повторно не создаётся.
- Нет записи в Timeline, FTS, Embeddings; нет LLM-обработки; нет редактирования.
- Покраснение, опрелости и другие реакции в журнале не хранятся — это `SelfReportedEvent`
  (`12-self-reported-events.md`).
- Красный, белый и чёрный стул провайдер выводит отдельной строкой для педиатра — как факт, без трактовки.

---

# 5. Repository

`DiaperRepository` (`internal/storage/diaper.go`)

```text
Add(d Diaper) (Diaper, error)
Get(id, userId string) (Diaper, error)
Remove(id, userId string) error
ListByUser(userId string, filter DateRange) ([]Diaper, error)  // старые первыми
```

Агрегации в репозитории нет — итоги считает Knowledge Provider `diapers` на Go по местным суткам ребёнка.
