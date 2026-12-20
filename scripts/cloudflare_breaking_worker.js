/**
 * Danish News Bot — Breaking News Radar, Exact Schedule Dispatcher & Admin Approval Webhook
 * (Cloudflare Worker, 100% Free Tier)
 *
 * Что делает воркер:
 * 1) По крону каждые 5 минут проверяет датские RSS (DR/TV2) на срочные новости -> `breaking_news`.
 * 2) По крону проверяет точное время в Копенгагене (Europe/Copenhagen, CET/CEST) и
 *    отправляет `scheduled_news` в 08:15, 10:20, 13:15, 17:25, 21:15 (без задержек GitHub schedule).
 * 3) Принимает Telegram Webhook (`POST /tg-webhook`) от кнопок «✅ Опублікувати в канал» / «❌ Пропустити»
 *    в ЛС админу и отправляет `publish_approved` в GitHub Actions.
 *
 * Секреты в Cloudflare Worker (Settings -> Variables and Secrets):
 * - GITHUB_PAT              (обязательно: GitHub токен с правом repo)
 * - TELEGRAM_TOKEN          (для кнопок в ЛС: токен Telegram-бота)
 * - TELEGRAM_ADMIN_ID       (для кнопок в ЛС: твой числовой Telegram ID)
 * - TELEGRAM_WEBHOOK_SECRET (рекомендуется: любая случайная строка для защиты webhook)
 *
 * KV Binding (Bindings -> KV namespace):
 * - DKNEWS_STATE
 */

const RSS_FEEDS = [
  "https://www.dr.dk/nyheder/service/feeds/senestenyt",
  "https://feeds.services.tv2.dk/api/feeds/nyheder/rss"
];

const BREAKING_KEYWORDS = [
  "breaking", "urgent", "haster", "særlig vigtigt",
  "lige nu", "pressemøde", "slår alarm", "evakueret",
  "just in", "opdatering:", "ekstra:"
];

// Точное датское расписание (Europe/Copenhagen)
const SCHEDULED_SLOTS = [
  { hour: 8, minute: 15 },
  { hour: 10, minute: 20 },
  { hour: 13, minute: 15 },
  { hour: 17, minute: 25 },
  { hour: 21, minute: 15 }
];
const SCHEDULE_WINDOW_MINUTES = 12;

const GITHUB_OWNER = "deusflow";
const GITHUB_REPO = "News";

export default {
  async scheduled(event, env, ctx) {
    ctx.waitUntil(Promise.all([
      checkFeeds(env),
      checkScheduledSlots(env)
    ]));
  },

  async fetch(request, env, ctx) {
    const reqUrl = new URL(request.url);

    // 1. Telegram Webhook для кнопок одобрения в ЛС
    if (reqUrl.pathname === "/tg-webhook" && request.method === "POST") {
      return handleTelegramWebhook(request, env);
    }

    // Проверка секрета для ручных/служебных маршрутов
    const tokenParam = reqUrl.searchParams.get("token") || "";
    const authHeader = (request.headers.get("Authorization") || "").replace(/^Bearer\s+/i, "").trim();
    const providedToken = tokenParam || authHeader;
    const expectedSecret = env.RADAR_SECRET || env.GITHUB_PAT || "";

    // 2. Одноразовая регистрация Telegram Webhook из браузера:
    //    https://<worker-url>/setup-webhook?token=<GITHUB_PAT>
    if (reqUrl.pathname === "/setup-webhook") {
      if (!expectedSecret || providedToken !== expectedSecret) {
        return new Response("Unauthorized: pass ?token=<GITHUB_PAT>", { status: 401 });
      }
      return setupTelegramWebhook(reqUrl.origin, env);
    }

    // 3. Ручной прогон радара и расписания:
    //    https://<worker-url>/?token=<GITHUB_PAT>
    if (!expectedSecret || providedToken !== expectedSecret) {
      return new Response("Danish News Radar & Admin Webhook active.", { status: 200 });
    }

    const [foundBreaking, scheduledSlot] = await Promise.all([
      checkFeeds(env),
      checkScheduledSlots(env)
    ]);
    return new Response(
      `Radar check complete. Found breaking: ${foundBreaking}, scheduled slot: ${scheduledSlot || "none"}`
    );
  }
};

// ──────────────────────────────────────────────────────────────────────────────
// Telegram Webhook: кнопки «✅ Опублікувати в канал» / «❌ Пропустити»
// ──────────────────────────────────────────────────────────────────────────────

async function setupTelegramWebhook(origin, env) {
  if (!env.TELEGRAM_TOKEN) {
    return new Response("Missing TELEGRAM_TOKEN secret in Cloudflare Worker", { status: 400 });
  }
  const webhookUrl = `${origin}/tg-webhook`;
  const payload = {
    url: webhookUrl,
    allowed_updates: ["callback_query"]
  };
  if (env.TELEGRAM_WEBHOOK_SECRET) {
    payload.secret_token = env.TELEGRAM_WEBHOOK_SECRET;
  }

  const resp = await fetch(`https://api.telegram.org/bot${env.TELEGRAM_TOKEN}/setWebhook`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload)
  });
  const body = await resp.text();
  return new Response(`setWebhook -> ${webhookUrl}\nStatus: ${resp.status}\n${body}`, {
    status: resp.status,
    headers: { "Content-Type": "text/plain; charset=utf-8" }
  });
}

async function handleTelegramWebhook(request, env) {
  if (env.TELEGRAM_WEBHOOK_SECRET) {
    const headerSecret = request.headers.get("X-Telegram-Bot-Api-Secret-Token") || "";
    if (headerSecret !== env.TELEGRAM_WEBHOOK_SECRET) {
      return new Response("Forbidden", { status: 403 });
    }
  }

  let update;
  try {
    update = await request.json();
  } catch {
    return new Response("Bad Request", { status: 400 });
  }

  const cb = update && update.callback_query;
  if (!cb || !cb.data) {
    return new Response("ok", { status: 200 });
  }

  const fromId = cb.from && cb.from.id ? String(cb.from.id) : "";
  const adminId = env.TELEGRAM_ADMIN_ID ? String(env.TELEGRAM_ADMIN_ID).trim() : "";
  if (adminId && fromId !== adminId) {
    await answerCallbackQuery(env.TELEGRAM_TOKEN, cb.id, "⛔ Доступ заборонено", true);
    return new Response("ok", { status: 200 });
  }

  const chatId = cb.message && cb.message.chat ? cb.message.chat.id : null;
  const messageId = cb.message ? cb.message.message_id : null;
  const data = String(cb.data);

  if (data.startsWith("skip:")) {
    await answerCallbackQuery(env.TELEGRAM_TOKEN, cb.id, "❌ Пропущено", false);
    if (chatId && messageId) {
      await clearInlineButtons(env.TELEGRAM_TOKEN, chatId, messageId);
    }
    return new Response("ok", { status: 200 });
  }

  if (data.startsWith("approve:")) {
    const hash = data.slice("approve:".length).trim();
    if (!hash) {
      await answerCallbackQuery(env.TELEGRAM_TOKEN, cb.id, "❌ Некоректний ID чернетки", true);
      return new Response("ok", { status: 200 });
    }

    const ok = await dispatchGitHubEvent(
      "publish_approved",
      { hash, chat_id: chatId, message_id: messageId },
      env.GITHUB_PAT
    );

    if (!ok) {
      await answerCallbackQuery(
        env.TELEGRAM_TOKEN,
        cb.id,
        "❌ Помилка GitHub API. Перевір GITHUB_PAT у Cloudflare.",
        true
      );
      return new Response("ok", { status: 200 });
    }

    await answerCallbackQuery(env.TELEGRAM_TOKEN, cb.id, "⏳ Публікую в канал (~15 сек)...", false);
    if (chatId && messageId) {
      await clearInlineButtons(env.TELEGRAM_TOKEN, chatId, messageId);
    }
    return new Response("ok", { status: 200 });
  }

  await answerCallbackQuery(env.TELEGRAM_TOKEN, cb.id, "OK", false);
  return new Response("ok", { status: 200 });
}

async function answerCallbackQuery(token, callbackQueryId, text, showAlert) {
  if (!token || !callbackQueryId) return;
  await fetch(`https://api.telegram.org/bot${token}/answerCallbackQuery`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      callback_query_id: callbackQueryId,
      text,
      show_alert: Boolean(showAlert)
    })
  });
}

async function clearInlineButtons(token, chatId, messageId) {
  if (!token || !chatId || !messageId) return;
  await fetch(`https://api.telegram.org/bot${token}/editMessageReplyMarkup`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      chat_id: chatId,
      message_id: messageId,
      reply_markup: { inline_keyboard: [] }
    })
  });
}

// ──────────────────────────────────────────────────────────────────────────────
// Breaking News Radar & Exact Schedule Dispatcher
// ──────────────────────────────────────────────────────────────────────────────

async function checkFeeds(env) {
  let foundBreaking = false;

  for (const feedUrl of RSS_FEEDS) {
    try {
      const response = await fetch(feedUrl, {
        headers: { "User-Agent": "Mozilla/5.0 (compatible; DK-NewsRadar/1.0)" }
      });

      if (!response.ok) {
        console.error(`${feedUrl} returned ${response.status}`);
        continue;
      }

      const text = await response.text();
      const items = text.match(/<(item|entry)>([\s\S]*?)<\/(item|entry)>/gi) || [];

      for (const item of items) {
        const titleMatch = item.match(/<title[^>]*><!\[CDATA\[(.*?)\]\]><\/title>/i) ||
                           item.match(/<title[^>]*>(.*?)<\/title>/i);
        const linkMatch = item.match(/<link[^>]*href=["']([^"']+)["']/i) ||
                          item.match(/<link[^>]*><!\[CDATA\[(.*?)\]\]><\/link>/i) ||
                          item.match(/<link[^>]*>(.*?)<\/link>/i) ||
                          item.match(/<guid[^>]*>(https?:\/\/[^\s<]+)<\/guid>/i);

        if (!titleMatch || !linkMatch) continue;

        const title = titleMatch[1].replace(/<!\[CDATA\[(.*?)\]\]>/gi, "$1").trim();
        const link = linkMatch[1].replace(/<!\[CDATA\[(.*?)\]\]>/gi, "$1").trim();

        const titleLower = title.toLowerCase();
        const isBreaking = BREAKING_KEYWORDS.some(kw => titleLower.includes(kw));

        if (isBreaking) {
          if (env.DKNEWS_STATE) {
            const alreadySent = await env.DKNEWS_STATE.get(link);
            if (alreadySent) continue;
            await env.DKNEWS_STATE.put(link, "sent", { expirationTtl: 86400 });
          }

          console.log(`🚨 BREAKING FOUND: ${title}`);
          const dispatched = await dispatchGitHubEvent("breaking_news", { title, url: link }, env.GITHUB_PAT);
          if (dispatched) {
            foundBreaking = true;
          }
        }
      }
    } catch (err) {
      console.error(`Failed to fetch ${feedUrl}:`, err);
    }
  }

  return foundBreaking;
}

function getCopenhagenDateTime(date = new Date()) {
  const formatter = new Intl.DateTimeFormat("en-CA", {
    timeZone: "Europe/Copenhagen",
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23"
  });

  const parts = {};
  for (const p of formatter.formatToParts(date)) {
    if (p.type !== "literal") {
      parts[p.type] = p.value;
    }
  }

  return {
    dateKey: `${parts.year}-${parts.month}-${parts.day}`,
    hour: Number(parts.hour),
    minute: Number(parts.minute)
  };
}

function pad2(num) {
  return String(num).padStart(2, "0");
}

async function checkScheduledSlots(env) {
  const { dateKey, hour, minute } = getCopenhagenDateTime();
  const nowMinutes = hour * 60 + minute;

  for (const slot of SCHEDULED_SLOTS) {
    const slotMinutes = slot.hour * 60 + slot.minute;
    const diff = nowMinutes - slotMinutes;
    const maxWindow = env.DKNEWS_STATE ? SCHEDULE_WINDOW_MINUTES : 5;

    if (diff < 0 || diff >= maxWindow) {
      continue;
    }

    const slotId = `${dateKey}-${pad2(slot.hour)}:${pad2(slot.minute)}`;
    const kvKey = `sched:${slotId}`;

    if (env.DKNEWS_STATE) {
      const alreadySent = await env.DKNEWS_STATE.get(kvKey);
      if (alreadySent) {
        continue;
      }
    } else {
      console.warn("DKNEWS_STATE KV binding missing; using narrow 5m schedule window.");
    }

    console.log(`⏰ SCHEDULED SLOT MATCHED (${slotId} Europe/Copenhagen)`);
    const ok = await dispatchGitHubEvent("scheduled_news", { slot: slotId }, env.GITHUB_PAT);
    if (ok) {
      if (env.DKNEWS_STATE) {
        await env.DKNEWS_STATE.put(kvKey, "sent", { expirationTtl: 86400 });
      }
      return slotId;
    }
  }

  return null;
}

async function dispatchGitHubEvent(eventType, clientPayload, pat) {
  if (!pat) {
    console.error("❌ GITHUB_PAT secret is missing!");
    return false;
  }

  const dispatchUrl = `https://api.github.com/repos/${GITHUB_OWNER}/${GITHUB_REPO}/dispatches`;

  const response = await fetch(dispatchUrl, {
    method: "POST",
    headers: {
      "Accept": "application/vnd.github.v3+json",
      "Authorization": `Bearer ${pat}`,
      "Content-Type": "application/json",
      "User-Agent": "Cloudflare-Worker-Radar"
    },
    body: JSON.stringify({
      event_type: eventType,
      client_payload: clientPayload
    })
  });

  if (!response.ok) {
    console.error(`❌ GitHub API Error (${eventType}, status ${response.status}):`, await response.text());
    return false;
  }

  console.log(`✅ Successfully triggered GitHub Action (${eventType})!`);
  return true;
}
