const app = document.querySelector("#app");
const notice = document.querySelector("#notice");
const searchButton = document.querySelector("#search");
let feedMode = "selected";

function showNotice(text) {
  if (!text) {
    notice.hidden = true;
    notice.textContent = "";
    return;
  }
  notice.hidden = false;
  notice.textContent = text;
}

async function api(path, options) {
  const response = await fetch(path, options);
  const data = await response.json().catch(() => ({}));
  if (!response.ok) {
    const error = new Error(data.error || response.statusText);
    error.payload = data;
    throw error;
  }
  return data;
}

function route() {
  const hash = location.hash || "#/";
  document.querySelector("#tab-feed").classList.toggle("active", !hash.startsWith("#/status") && !hash.startsWith("#/v/"));
  document.querySelector("#tab-status").classList.toggle("active", hash.startsWith("#/status"));
  if (hash.startsWith("#/status")) return renderStatus();
  if (hash.startsWith("#/v/")) return renderDetail(hash.slice(4));
  return renderFeed();
}

function esc(text) {
  return String(text ?? "").replace(/[&<>"']/g, (ch) => ({
    "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;",
  }[ch]));
}

function roles(list, duplicate) {
  const badges = (list || []).map((role) => `<span class="badge">${esc(role)}</span>`).join("");
  const dup = duplicate ? `<span class="badge dup">повтор</span>` : "";
  return `<div class="roles">${badges}${dup}</div>`;
}

function selectionMark(item) {
  if (!item.selected) return "";
  const how = item.selection_source === "manual" ? "вручную" : "авто";
  return `<span class="badge">в отобранных · ${how}</span>`;
}

function feedActions(item) {
  if (feedMode === "selected" && item.selected) {
    return `<div class="row"><button type="button" data-unselect="${item.id}">Убрать из отобранных</button></div>`;
  }
  if (!item.selected) {
    return `<div class="row"><button type="button" data-select="${item.id}">В отобранные</button></div>`;
  }
  return "";
}

function bindFeedButton(host, selector, datasetKey, action) {
  host.querySelectorAll(selector).forEach((button) => {
    button.addEventListener("click", async () => {
      button.disabled = true;
      try {
        await api(`/api/vacancies/${button.dataset[datasetKey]}/${action}`, { method: "POST" });
        renderFeed();
      } catch (error) {
        showNotice(error.message);
        button.disabled = false;
      }
    });
  });
}

async function renderFeed() {
  app.innerHTML = `<div class="filters">
    <button type="button" data-mode="selected" class="${feedMode === "selected" ? "active" : ""}">Отобранные</button>
    <button type="button" data-mode="all" class="${feedMode === "all" ? "active" : ""}">Все сохранённые</button>
  </div><div id="feed" class="muted">Загрузка…</div>`;
  app.querySelectorAll("[data-mode]").forEach((button) => {
    button.addEventListener("click", () => {
      feedMode = button.dataset.mode;
      renderFeed();
    });
  });
  try {
    const data = await api(`/api/vacancies?view=${feedMode}`);
    const host = document.querySelector("#feed");
    if (!data.vacancies.length) {
      host.className = "empty";
      host.textContent = feedMode === "selected"
        ? "В отобранных пока пусто. Автофильтр DevOps/сисадмин сработает при поиске, либо добавьте пост во «Все сохранённые»."
        : "Пока нет сохранённых постов с #вакансия. Нажмите «Искать сейчас» или дождитесь ежедневного запуска.";
      return;
    }
    host.className = "";
    host.innerHTML = data.vacancies.map((item) => `
      <article class="card">
        <a href="#/v/${item.id}">
          <div class="meta">${esc(item.message_at)} · ${esc(item.status)}</div>
          ${roles(item.matched_roles, item.duplicate_of)}
          ${selectionMark(item)}
          <p class="snippet">${esc(item.text.slice(0, 280))}</p>
        </a>
        ${feedActions(item)}
      </article>`).join("");
    bindFeedButton(host, "[data-select]", "select", "select");
    bindFeedButton(host, "[data-unselect]", "unselect", "unselect");
  } catch (error) {
    document.querySelector("#feed").textContent = error.message;
  }
}

async function renderDetail(id) {
  app.innerHTML = `<p class="muted">Загрузка…</p>`;
  try {
    const item = await api(`/api/vacancies/${id}`);
    const read = item.status === "new"
      ? `<button id="mark" type="button">Прочитано</button>`
      : "";
    const pick = item.selected
      ? `<button id="unselect" type="button">Убрать из отобранных</button>`
      : `<button id="select" type="button">В отобранные</button>`;
    app.innerHTML = `
      <a class="meta" href="#/">← Лента</a>
      <article class="panel">
        <div class="meta">${esc(item.message_at)} · ${esc(item.status)} · #${item.message_id}</div>
        ${roles(item.matched_roles, item.duplicate_of)}
        ${selectionMark(item)}
        <p class="full">${esc(item.text)}</p>
        <div class="row">
          <a class="linkish" href="${esc(item.link)}" target="_blank" rel="noopener">Открыть в Telegram</a>
          ${pick}
          ${read}
        </div>
      </article>`;
    const select = document.querySelector("#select");
    if (select) {
      select.addEventListener("click", async () => {
        select.disabled = true;
        try {
          await api(`/api/vacancies/${id}/select`, { method: "POST" });
          renderDetail(id);
        } catch (error) {
          showNotice(error.message);
          select.disabled = false;
        }
      });
    }
    const unselect = document.querySelector("#unselect");
    if (unselect) {
      unselect.addEventListener("click", async () => {
        unselect.disabled = true;
        try {
          await api(`/api/vacancies/${id}/unselect`, { method: "POST" });
          renderDetail(id);
        } catch (error) {
          showNotice(error.message);
          unselect.disabled = false;
        }
      });
    }
    const mark = document.querySelector("#mark");
    if (mark) {
      mark.addEventListener("click", async () => {
        mark.disabled = true;
        try {
          await api(`/api/vacancies/${id}/read`, { method: "POST" });
          renderDetail(id);
        } catch (error) {
          showNotice(error.message);
          mark.disabled = false;
        }
      });
    }
  } catch (error) {
    app.innerHTML = `<p>${esc(error.message)}</p>`;
  }
}

async function renderStatus() {
  app.innerHTML = `<p class="muted">Загрузка…</p>`;
  try {
    const status = await api("/api/status");
    const run = status.last_run
      ? `${esc(status.last_run.status)} · найдено ${status.last_run.found}, добавлено ${status.last_run.added}
         <div class="muted">${esc(status.last_run.started_at)}${status.last_run.error ? " · " + esc(status.last_run.error) : ""}</div>`
      : "ещё не было";
    const session = status.session_ok ? "сессия отмечалась как авторизованная" : "сессия ещё не подтверждена поиском или входом";
    app.innerHTML = `
      <section class="panel">
        <h2>База</h2>
        <p>отобранных ${status.counts.selected} · всего ${status.counts.total} · новых ${status.counts.new} · прочитанных ${status.counts.read} · повторов ${status.counts.archived}</p>
        <p class="muted">${esc(session)}. Файл сессии: ${status.session_file ? "есть" : "нет"}.</p>
      </section>
      <section class="panel">
        <h2>Последний запуск</h2>
        <p>${run}</p>
        <p class="muted">Курсор сообщения ${status.checkpoint.message_id || "ещё нет"}${status.checkpoint.catching_up ? " · дочитываем историю" : ""}</p>
      </section>
      <section class="panel">
        <h2>Расписание</h2>
        <p>${String(status.schedule.hour).padStart(2, "0")}:${String(status.schedule.minute).padStart(2, "0")} ${esc(status.schedule.timezone)}</p>
        <p class="muted">${status.schedule.due ? "Время запуска сегодня уже было, успешный поиск ещё не отмечен." : "Либо время ещё не наступило, либо сегодняшний запуск уже успешен."} Следующая отметка: ${esc(status.schedule.next_at)}</p>
        <p class="muted">Поставьте страницу на экран из меню браузера: «Добавить на главный экран». Открывайте её только с этого телефона, пока serve запущен.</p>
      </section>`;
  } catch (error) {
    app.innerHTML = `<p>${esc(error.message)}</p>`;
  }
}

searchButton.addEventListener("click", async () => {
  searchButton.disabled = true;
  showNotice("Ищем…");
  try {
    const data = await api("/api/search", { method: "POST" });
    const run = data.run || {};
    showNotice(`Готово: найдено ${run.found ?? 0}, добавлено ${run.added ?? 0}.`);
  } catch (error) {
    showNotice(error.message);
  } finally {
    searchButton.disabled = false;
    // A failed search is still a run row. Refresh the open screen so Status
    // shows the new error instead of the previous attempt.
    route();
  }
});

window.addEventListener("hashchange", route);
if ("serviceWorker" in navigator) {
  navigator.serviceWorker.register("/sw.js").catch(() => {});
}
route();
