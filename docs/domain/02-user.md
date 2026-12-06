# User

> **Статус:** Draft
>
> **Раздел:** Domain
>
> **Версия:** 1.0
>
> **Связанные документы**
>
> - 01-overview.md
> - ../architecture/01-overview.md
> - ../architecture/06-storage.md

---

# 1. Назначение

User — корневая сущность (Aggregate Root) доменной модели. Все остальные сущности принадлежат конкретному пользователю и существуют только в его контексте.

User не создаётся и не изменяется через MCP или во время работы сервиса — он полностью определяется статической конфигурацией (см. `../architecture/01-overview.md` §4).

---

# 2. Поля

| Поле | Тип | Обязательно | Описание |
|------|-----|-------------|----------|
| `id` | string | ✅ | Уникальный идентификатор пользователя внутри сервиса (например `alex`). Используется как значение параметра `userId` во всех MCP Tools. |
| `displayName` | string | ✅ | Отображаемое имя. |
| `birthDate` | date | ❌ | Дата рождения. Используется для расчёта возраста в Medical Profile и для возрастных референсных диапазонов Lab Result. |
| `sex` | enum (`male`, `female`) | ❌ | Используется для референсных диапазонов, специфичных по полу. |
| `language` | string | ❌ | Код или название языка (например `ru`, `Russian`) — Nutrition Advisor (`../adr/006-nutrition-guidance.md`) пишет диетические ограничения/рекомендации на этом языке. Пусто — модель сама определяет язык по остальным входным данным (диагнозам, симптомам и т.д.). |
| `sharedWith` | string[] | ❌ | Список `id` других пользователей, которым разрешено **читать** данные этого пользователя. Пусто по умолчанию — данные видны только владельцу. См. §4. |
| `encryption` | bool | ❌ | Включает шифрование данных этого пользователя (см. `../architecture/06-storage.md` §14). По умолчанию `false`. |

---

# 3. Источник данных

User не хранится в SQLite.

Источник истины — статический YAML-файл, загружаемый в память при старте сервиса (см. `../architecture/01-overview.md` §4).

Это делает User единственной сущностью домена, не имеющей собственного Repository поверх SQLite — `UserRepository` в данном случае оборачивает in-memory конфигурацию, а не таблицу.

---

# 4. Совместный доступ (`sharedWith`)

`sharedWith` — это allowlist на чтение, не более.

## Что разрешает

Пользователь `B`, присутствующий в `A.sharedWith`, может получить данные `A` через MCP Tools, поддерживающие параметр `subjectId` (`medical.ask`, `medical.profile`, `medical.timeline`, `medical.list_documents`) и через Tools, работающие с конкретным ресурсом (`medical.download_file`, `medical.get_document`, включая оригинальный файл по `fileUri` из его ответа) — см. `../mcp/01-overview.md` §11.

## Что не разрешает

- изменение данных `A` пользователем `B` — для этого нужен отдельный `writableWith` (см. ниже); `sharedWith` сам по себе изменять не позволяет;
- транзитивный доступ (`sharedWith` не образует граф — если `A` разрешил `B`, а `B` разрешил `C`, это не даёт `C` доступа к данным `A`);
- обратный доступ (наличие `B` в `A.sharedWith` не означает, что `A` может читать данные `B`; направление всегда одно).

## Право записи (`writableWith`)

`writableWith` (`writable_with` в YAML) — allowlist на запись: пользователь `B` из `A.writableWith` может
добавлять и удалять записи в карте `A` через `medical.log_event`, `medical.delete_event`,
`medical.log_fetal_movements`, `medical.delete_fetal_movements`, `medical.log_feeding`,
`medical.delete_feeding`, `medical.log_diaper`, `medical.delete_diaper`, `medical.log_sleep`,
`medical.finish_sleep`, `medical.edit_last_sleep`, `medical.delete_sleep`, `medical.log_vital_signs`, `medical.delete_vital_sign`
(с `subjectId: A` для записи). Типичные случаи — родитель ведёт карту ребёнка
(кормления, подгузники, сон, вес, симптомы), партнёр записывает шевеления. Остальные Tools записи
(`medical.upload_document` и др.) по-прежнему требуют точного совпадения владельца.

Каждый id из `writableWith` обязан присутствовать и в `sharedWith` — иначе конфигурация отклоняется при
загрузке. Запись никогда не даёт чтения неявно: `sharedWith` всегда полностью отвечает на вопрос «кто
видит эту карту». Отсюда же следует несовместимость с `encryption` (через `sharedWith`). См.
`../adr/011-journals.md` §3.

## Отказ в доступе

Если `subjectId` (или владелец запрашиваемого ресурса) не совпадает с `userId` и не входит в `sharedWith`, сервис отвечает так же, как если бы `subjectId`/ресурс не существовал — см. `../mcp/01-overview.md` §11 и `feedback`-принцип "не раскрывать существование чужих данных".

---

# 5. Инварианты

- `id` уникален и неизменяем в рамках запущенного процесса сервиса; изменение состава пользователей требует перезапуска сервиса (конфигурация загружается один раз при старте).
- `encryption == true` и непустой `sharedWith` взаимоисключающи — конфигурация с обоими значениями должна быть отклонена при загрузке (см. `../architecture/06-storage.md` §14).
- Каждый вызов, принимающий `userId`/`subjectId`, обязан проверить существование пользователя с этим `id` в конфигурации до выполнения любой операции; иначе — ошибка `USER_NOT_FOUND`.

---

# 6. Отношения

```text
User (1) ──── (*) MedicalDocument
User (1) ──── (*) File
User (1) ──── (*) TimelineEvent
User (1) ──── (1) MedicalProfile
User (1) ──── (*) Medication
User (1) ──── (*) Diagnosis
User (1) ──── (*) Procedure
User (1) ──── (*) LabResult
User (1) ──── (*) VitalSign
User (1) ──── (*) Allergy
```

Каждая перечисленная сущность обязана хранить `userId` и участвовать в запросах, отфильтрованных по нему — независимо от `sharedWith` (см. `miranda-service-skeleton/CLAUDE.md` §"Multi-tenant / multi-user services").

---

# 7. Repository

`UserRepository`

```text
FindByID(id string) (User, error)
List() ([]User, error)
```

Только для чтения — User не имеет операций записи через доменный слой.
