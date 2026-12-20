# ☁️ Гайд по настройке Cloudflare Worker (Расписание + Молнии + Кнопки в ЛС)

Бесплатный Cloudflare Worker (`danish-news-radar`, $0/мес) решает сразу 3 задачи:
1. **Точное расписание:** будит `news.yml` минута-в-минуту в `08:15, 10:20, 13:15, 17:25, 21:15` по Копенгагену (обходя 1–10-часовые задержки `on: schedule` в GitHub Actions).
2. **Радар молний:** каждые 5 минут проверяет DR/TV2 на срочные новости и будит `breaking.yml`.
3. **Кнопки одобрения в ЛС:** принимает нажатия «✅ Опублікувати в канал» / «❌ Пропустити» под позитивными и школьными новостями в твоём ЛС и запускает `approve.yml`.

---

## Обновление уже созданного воркера (`danish-news-radar`)

### Шаг 1. Обнови код воркера
1. Открой [dash.cloudflare.com](https://dash.cloudflare.com) → **Compute → Workers & Pages → `danish-news-radar`**.
2. В правом верхнем углу нажми **`</> Edit code`**.
3. Выдели и удали старый код, вставь весь актуальный код из [`scripts/cloudflare_breaking_worker.js`](../scripts/cloudflare_breaking_worker.js).
4. Нажми **Deploy** в правом верхнем углу и вернись на страницу воркера.

### Шаг 2. Добавь / проверь секреты
1. На странице `danish-news-radar` открой вкладку **Settings** → раздел **Variables and Secrets** → **Add**.
2. Убедись, что добавлены 4 секрета (тип **Secret**):
   - `GITHUB_PAT` — твой GitHub Personal Access Token (classic) с правом `repo`. *(Если старому токену больше 90 дней, лучше перевыпусти новый в GitHub → Settings → Developer settings → Personal access tokens → Tokens (classic), выбери Expiration: No expiration или 1 year, галочка `repo`).*
   - `TELEGRAM_TOKEN` — тот же токен бота, что лежит в секретах GitHub.
   - `TELEGRAM_ADMIN_ID` — твой числовой Telegram ID (тот же, что в секретах GitHub).
   - `TELEGRAM_WEBHOOK_SECRET` — любая придуманная строка из букв и цифр (например, `dknews_hook_948271`), защищает webhook от чужих запросов.
3. Нажми **Deploy** (сохранить).

### Шаг 3. Поставь крон раз в 5 минут
1. В **Settings** → **Trigger Events** (или **Cron Triggers**) найди текущий триггер (сейчас раз в 10 мин).
2. Поменяй расписание на **`*/5 * * * *`** (каждые 5 минут) и сохрани.
3. Проверь во вкладке **Bindings**, что `DKNEWS_STATE` по-прежнему привязан (он у тебя уже есть).

### Шаг 4. Подключи кнопки Telegram в 1 клик
Открой в браузере один раз ссылку (подставь свой `GITHUB_PAT`):
```text
https://danish-news-radar.deuswork.workers.dev/setup-webhook?token=ТВОЙ_GITHUB_PAT
```
На экране должно появиться:
```text
Status: 200
{"ok":true,"result":true,"description":"Webhook was set"}
```

### Шаг 5. Быстрая проверка
Открой в браузере:
```text
https://danish-news-radar.deuswork.workers.dev/?token=ТВОЙ_GITHUB_PAT
```
Должно ответить `Radar check complete. Found breaking: false, scheduled slot: none`.
После этого в ближайший слот (`08:15`, `10:20`, `13:15`, `17:25` или `21:15` по Дании) в GitHub Actions появится запуск `Danish News Bot - Scheduled` с пометкой `repository_dispatch`, а под следующей позитивной/школьной новостью в твоём ЛС появятся кнопки **«✅ Опублікувати в канал»** и **«❌ Пропустити»**.
