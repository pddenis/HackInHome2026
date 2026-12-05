"use strict";

const byId = (id) => document.getElementById(id);
const ui = Object.fromEntries([
  "demo", "warehouse-demo", "demo-menu", "upload", "replace-upload", "file", "feedback", "import-error",
  "intro-description", "navigation", "file-actions", "export", "data-source", "data-title", "data-description", "workspace",
  "file-drop-overlay",
  "queue-scroll", "requests", "stock", "stock-description", "detail-panel", "detail-title", "detail-context",
  "detail-status", "detail-note", "detail-available",
  "detail-short-header", "detail-items", "cancel-panel", "cancel", "confirmation",
  "confirm-description", "confirm-transfers", "status-filters", "request-search",
  "filter-material", "filter-warehouse-label", "filter-warehouse", "filter-count",
  "reset-filters", "queue-empty", "queue-empty-text", "empty-reset", "stock-location-label",
  "stock-location", "stock-search", "stock-scroll", "stock-empty",
  "transfer-plan", "transfer-items", "palette-options", "rows-per-page",
  "import-error-message", "import-error-details", "import-error-position", "import-error-field", "import-error-path",
  "storage-warning",
  "open-editor", "save-source", "source-editor", "apply-editor",
].map((id) => [id, byId(id)]));

const statuses = {
  reserved: "В резерве",
  waiting: "Ожидает",
  cancelled: "Отменена",
};

const number = new Intl.NumberFormat("ru-RU");
const warehouseCount = new Intl.PluralRules("ru-RU");
const statusButtons = Array.from(ui["status-filters"].querySelectorAll("button"));
const paletteOptions = Array.from(ui["palette-options"].querySelectorAll("input"));
const palettePreference = "material-reserve.palette";
const pageSizePreference = "material-reserve.page-size";
const pageSizes = [5, 10, 20, 50];
const pages = ["home", "analytics", "settings"];
const pageLinks = ui.navigation.querySelectorAll("a[data-page]");
let currentPage = "home";
let state = null;
let selectedId = null;
let selectedStatus = "";
let busy = false;
let sourceFileHandle = null;
let detailSelection = null;
let pageSize = 10;
const pagers = new Map();

function readPreference(key) {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

function savePreference(key, value) {
  try {
    localStorage.setItem(key, value);
  } catch {
    // The preference still applies for this session.
  }
}

function restorePalette() {
  const saved = readPreference(palettePreference);
  const choice = paletteOptions.find((option) => option.value === saved);
  if (choice) {
    choice.checked = true;
    document.documentElement.dataset.palette = choice.value;
  }
}

for (const choice of paletteOptions) {
  choice.addEventListener("change", () => {
    document.documentElement.dataset.palette = choice.value;
    savePreference(palettePreference, choice.value);
  });
}
restorePalette();

const savedPageSize = Number(readPreference(pageSizePreference));
if (pageSizes.includes(savedPageSize)) pageSize = savedPageSize;
ui["rows-per-page"].value = String(pageSize);
ui["rows-per-page"].addEventListener("change", () => {
  const nextSize = Number(ui["rows-per-page"].value);
  if (!pageSizes.includes(nextSize) || nextSize === pageSize) return;
  pageSize = nextSize;
  savePreference(pageSizePreference, String(pageSize));
  for (const pager of pagers.values()) pager.page = 0;
  render();
});

function renderPage(focus = false) {
  const hash = (globalThis.location?.hash ?? "").slice(1);
  const page = pages.includes(hash) ? hash : "home";
  const changed = currentPage !== page;
  currentPage = page;
  for (const name of pages) byId(name).hidden = currentPage !== name;
  for (const link of pageLinks) {
    if (link.dataset.page === currentPage) link.setAttribute("aria-current", "page");
    else link.removeAttribute("aria-current");
  }
  if (currentPage === "analytics") renderAnalytics();
  if (focus && changed) {
    globalThis.scrollTo(0, 0);
    byId(currentPage + "-title").focus({ preventScroll: true });
  }
}

globalThis.addEventListener?.("hashchange", () => renderPage(true));
byId("skip-link").addEventListener("click", (event) => {
  event.preventDefault();
  byId(currentPage + "-title").focus();
});

function showHome() {
  if (currentPage !== "home") {
    globalThis.location.hash = "home";
    renderPage(true);
  }
}

function el(tag, value = "", className = "") {
  const node = document.createElement(tag);
  node.textContent = value;
  node.className = className;
  return node;
}

function statusPill(status) {
  return el("span", statuses[status], "pill " + status);
}

function quantities(values) {
  return Object.entries(values).map(([code, quantity]) => [code, number.format(quantity)]);
}

function notify(target, message, error = false) {
  target.hidden = !message;
  target.textContent = message;
  if (target === ui.feedback) {
    target.classList.toggle("error", error);
    target.setAttribute("role", error ? "alert" : "status");
  }
}

function showImportError(error) {
  const location = error?.location ?? error?.cause?.location;
  const path = location?.path;
  ui["import-error-details"].open = false;
  ui["import-error-position"].textContent = location?.line
    ? `Строка ${location.line}, столбец ${location.column}${location.parent ? " (место для добавления поля)" : ""}.`
    : "Ошибка относится к загрузке целиком.";
  ui["import-error-field"].hidden = !path;
  ui["import-error-path"].textContent = path ?? "";
  ui["import-error"].hidden = !error;
  ui["import-error-message"].textContent = error?.message ?? "";
}

async function api(path, options) {
  let response;
  try {
    response = await fetch("/api/" + path, options);
  } catch {
    throw new Error("Сервер недоступен. Проверьте, что приложение запущено.");
  }
  const payload = await response.json();
  if (!response.ok) {
    throw Object.assign(new Error(payload.error || "Действие не выполнено."), { location: payload.location });
  }
  return payload;
}

async function run(action, errorTarget = ui.feedback) {
  if (busy) return;
  const previousFocus = document.activeElement;
  busy = true;
  const controls = [ui.demo, ui["warehouse-demo"], ui.upload, ui["replace-upload"], ui.cancel,
    ui["open-editor"], ui["save-source"], ui["apply-editor"]];
  for (const control of controls) control.disabled = true;
  ui["demo-menu"].dataset.busy = "true";
  if (errorTarget === ui["import-error"]) showImportError();
  try {
    await action();
  } catch (error) {
    if (errorTarget === ui["import-error"]) showImportError(error);
    else notify(errorTarget, error.message, true);
  } finally {
    busy = false;
    for (const control of controls) control.disabled = false;
    ui["demo-menu"].dataset.busy = "false";
    if (document.activeElement === document.body && previousFocus?.isConnected) {
      if (previousFocus === ui.upload && ui.upload.hidden) ui["data-source"].focus({ preventScroll: true });
      else if (!previousFocus.closest("[hidden]")) previousFocus.focus();
    }
  }
}

function setOptions(select, placeholder, values) {
  select.replaceChildren(new Option(placeholder, ""), ...values.map((value) => new Option(value, value)));
  select.value = "";
}

function showDataset(loaded, name) {
  state = loaded;
  selectedId = null;
  detailSelection = null;
  for (const pager of pagers.values()) pager.page = 0;
  const hasData = Boolean(loaded);
  const locations = Object.keys(loaded?.warehouses ?? {}).sort();
  ui["data-source"].classList.toggle("loaded", hasData);
  ui["data-title"].textContent = hasData ? name : "Загрузите файл с заявками";
  ui["data-description"].textContent = hasData
    ? formatWarehouseCount(locations.length || 1)
    : "Выберите JSON с заявками и остатками. Резервы рассчитаются автоматически.";
  setOptions(ui["filter-material"], "Все материалы", Object.keys(loaded?.stock ?? {}).sort());
  setOptions(ui["filter-warehouse"], "Все склады", locations);
  setOptions(ui["stock-location"], "Все склады", locations);
  ui["stock-search"].value = "";
  ui["filter-warehouse-label"].hidden = locations.length === 0;
  ui["stock-location-label"].hidden = locations.length === 0;
  clearFilters();
  render();
  showImportError();
  notify(ui.feedback, "");
}

function formatWarehouseCount(count) {
  const forms = { one: "склад", few: "склада", many: "складов", other: "склада" };
  return number.format(count) + " " + forms[warehouseCount.select(count)];
}

function clearFilters() {
  selectedStatus = "";
  resetPage("queue");
  ui["request-search"].value = "";
  ui["filter-material"].value = "";
  ui["filter-warehouse"].value = "";
}

function resetPage(name) {
  const pager = pagers.get(name);
  if (pager) pager.page = 0;
}

function paginate(name, rows, redraw) {
  let pager = pagers.get(name);
  if (!pager) {
    const nav = byId(name + "-pages");
    const back = el("button", "Назад", "button secondary");
    const next = el("button", "Вперёд", "button secondary");
    const label = el("span");
    label.setAttribute("role", "status");
    back.type = next.type = "button";
    nav.append(back, label, next);
    pager = { page: 0, nav, back, next, label };
    back.addEventListener("click", () => { pager.page--; redraw(); });
    next.addEventListener("click", () => { pager.page++; redraw(); });
    pagers.set(name, pager);
  }
  const pages = Math.max(1, Math.ceil(rows.length / pageSize));
  pager.page = Math.max(0, Math.min(pager.page, pages - 1));
  pager.nav.hidden = pages === 1;
  pager.back.disabled = pager.page === 0;
  pager.next.disabled = pager.page === pages - 1;
  pager.label.textContent = `${pager.page + 1} из ${pages}`;
  const start = pager.page * pageSize;
  return rows.slice(start, start + pageSize);
}

function render() {
  ui["intro-description"].hidden = Boolean(state);
  ui["file-actions"].hidden = !state;
  ui.upload.hidden = Boolean(state);
  ui.workspace.hidden = !state;
  ui.export.hidden = !state;
  if (currentPage === "analytics") renderAnalytics();
  if (!state) return;
  const counts = { reserved: 0, waiting: 0, cancelled: 0 };
  for (const request of state.requests) counts[request.status] += 1;
  byId("count-all").textContent = number.format(state.requests.length);
  for (const [status, count] of Object.entries(counts)) {
    byId("count-" + status).textContent = number.format(count);
  }
  renderQueue();
  renderStock();
}

function renderQueue() {
  const search = ui["request-search"].value.trim().toLowerCase();
  const material = ui["filter-material"].value;
  const warehouse = ui["filter-warehouse"].value;
  const filtered = Boolean(selectedStatus || search || material || warehouse);
  const requests = state.requests.filter((request) =>
    (!selectedStatus || request.status === selectedStatus)
    && (!search || request.id.toLowerCase().includes(search))
    && (!material || Object.hasOwn(request.items, material))
    && (!warehouse || request.warehouse === warehouse),
  );
  for (const button of statusButtons) {
    button.setAttribute("aria-pressed", String(button.dataset.status === selectedStatus));
  }
  const visible = paginate("queue", requests, renderQueue);
  if (!visible.some((request) => request.id === selectedId)) {
    selectedId = visible.find((request) => request.status === "waiting")?.id
      ?? visible[0]?.id ?? null;
  }
  ui["filter-count"].textContent = "Показано " + number.format(visible.length)
    + " из " + number.format(state.requests.length)
    + (filtered && visible.length < requests.length ? ` · Найдено ${number.format(requests.length)}` : "");
  ui["reset-filters"].disabled = !filtered;
  ui["queue-scroll"].hidden = requests.length === 0;
  ui["queue-empty"].hidden = requests.length > 0;
  ui["queue-empty-text"].textContent = filtered ? "Заявки по этим фильтрам не найдены." : "В наборе нет заявок.";
  ui["empty-reset"].hidden = !filtered;
  renderRequests(visible);
  renderDetail();
}

function renderRequests(requests) {
  const rows = requests.map((request) => {
    const row = el("tr");
    row.dataset.selected = String(request.id === selectedId);
    const label = el("button", request.id, "row-link");
    label.type = "button";
    label.setAttribute("aria-controls", "detail");
    label.setAttribute("aria-pressed", String(request.id === selectedId));
    row.addEventListener("click", () => select(request.id));

    const idCell = el("td");
    idCell.append(label);
    const metadata = el("small", "", request.warehouse ? "queue-meta" : "queue-meta compact-only");
    if (request.warehouse) metadata.append(document.createTextNode(request.warehouse));
    metadata.append(el("span", (request.warehouse ? " · " : "") + "Приоритет " + request.priority, "compact-priority"));
    idCell.append(metadata);

    const shortages = quantities(request.deficit);
    const shortagePreview = shortages.slice(0, 2).map(([code, count]) => code + " × " + count);
    const remaining = shortages.length - shortagePreview.length;
    if (remaining > 0) shortagePreview.push("ещё " + number.format(remaining));
    const shortageText = shortagePreview.join(", ");
    const status = el("td");
    status.append(statusPill(request.status));
    if (shortageText) status.append(el("small", shortageText, "compact-deficit deficit"));
    row.append(idCell, el("td", request.priority, "wide-column"), status,
      el("td", shortageText || "—", "wide-column " + (shortageText ? "deficit" : "quiet")));
    return row;
  });
  ui.requests.replaceChildren(...rows);
  ui["queue-scroll"].scrollTop = 0;
}

function select(id) {
  selectedId = id;
  for (const row of ui.requests.rows) {
    const button = row.querySelector("button");
    const selected = button.textContent === id;
    row.dataset.selected = String(selected);
    button.setAttribute("aria-pressed", String(selected));
  }
  renderDetail();
  if (matchMedia("(max-width: 1080px)").matches) {
    const title = ui["detail-title"];
    title.scrollIntoView({ block: "start" });
    title.focus({ preventScroll: true });
  }
}

function renderStock() {
  const location = ui["stock-location"].value;
  const search = ui["stock-search"].value.trim().toLowerCase();
  const stock = location ? state.warehouses[location] : state;
  ui["stock-description"].textContent = !location && state.warehouses
    ? "Свободно для новых резервов на всех складах"
    : "Свободно для новых резервов";
  const materials = quantities(stock.free_stock).filter(([code]) => code.toLowerCase().includes(search));
  const rows = paginate("stock", materials, renderStock).map(([code, free]) => {
    const row = el("tr");
    row.append(el("td", code), el("td", free, "number"), el("td", number.format(stock.stock[code]), "quiet"));
    return row;
  });
  ui.stock.replaceChildren(...rows);
  ui["stock-scroll"].hidden = rows.length === 0;
  ui["stock-scroll"].scrollTop = 0;
  const emptyMessage = search
    ? "Материалы по этому запросу не найдены."
    : "На складе нет материалов.";
  notify(ui["stock-empty"], rows.length ? "" : emptyMessage);
}

function renderDetail() {
  const request = state.requests.find((item) => item.id === selectedId);
  ui["detail-panel"].hidden = !request;
  if (!request) return;
  if (detailSelection !== request.id) {
    detailSelection = request.id;
    resetPage("detail");
    resetPage("transfer");
  }
  ui["detail-title"].textContent = "Заявка " + request.id;
  ui["detail-status"].replaceChildren(statusPill(request.status));

  const waiting = request.status === "waiting";
  const reserved = request.status === "reserved";
  const cancelled = request.status === "cancelled";
  ui["detail-context"].textContent = (request.warehouse ? "Склад " + request.warehouse + " · " : "")
    + "Приоритет " + number.format(request.priority);
  ui["detail-note"].hidden = reserved;
  ui["detail-note"].classList.toggle("cancelled-note", cancelled);
  ui["detail-note"].textContent = waiting
    ? "Заявка получит резерв, когда хватит всех позиций."
    : "Материалы освобождены, заявка снята с распределения.";
  ui["detail-available"].hidden = cancelled;
  ui["detail-available"].textContent = reserved ? "В резерве" : (request.warehouse ? "Свободно всего" : "Свободно");
  ui["detail-short-header"].hidden = !waiting;
  ui["cancel-panel"].hidden = !reserved;

  const rows = paginate("detail", quantities(request.items), renderDetail).map(([code, needed]) => {
    const row = el("tr");
    row.append(el("td", code), el("td", needed));
    if (!cancelled) row.append(el("td", reserved ? needed : number.format(state.free_stock[code])));
    if (waiting) {
      const shortage = Object.hasOwn(request.deficit, code) ? request.deficit[code] : 0;
      row.append(el("td", shortage > 0 ? number.format(shortage) : "—", shortage > 0 ? "deficit" : "quiet"));
    }
    return row;
  });
  ui["detail-items"].replaceChildren(...rows);

  const transfers = request.transfers ?? [];
  ui["transfer-plan"].hidden = transfers.length === 0;
  ui["transfer-items"].replaceChildren(...paginate("transfer", transfers, renderDetail).map((transfer) => {
    const row = el("tr");
    row.append(el("td", transfer.from), el("td", transfer.to),
      el("td", transfer.material), el("td", number.format(transfer.quantity), "number"));
    return row;
  }));
}

for (const button of statusButtons) {
  button.addEventListener("click", () => {
    selectedStatus = button.dataset.status;
    resetPage("queue");
    renderQueue();
  });
}
for (const [id, event] of [["request-search", "input"], ["filter-material", "change"], ["filter-warehouse", "change"]]) {
  ui[id].addEventListener(event, () => { resetPage("queue"); renderQueue(); });
}
for (const [id, event] of [["stock-search", "input"], ["stock-location", "change"]]) {
  ui[id].addEventListener(event, () => { resetPage("stock"); renderStock(); });
}
for (const button of [ui["reset-filters"], ui["empty-reset"]]) {
  button.addEventListener("click", () => {
    clearFilters();
    renderQueue();
    ui["request-search"].focus();
  });
}

function importFile(file, fileHandle = null) {
  return run(async () => {
    showHome();
    const loaded = await api("import", {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-Source-Name": encodeURIComponent(file.name) },
      body: file,
      sourceHandle: fileHandle,
    }).catch((error) => {
      throw new Error(`Не удалось загрузить файл «${file.name}». ${error.message}`, { cause: error });
    });
    sourceFileHandle = fileHandle;
    showDataset(loaded, file.name);
  }, ui["import-error"]);
}

const jsonFileTypes = [{ description: "JSON", accept: { "application/json": [".json"] } }];

async function chooseInputFile() {
  if (typeof globalThis.showOpenFilePicker === "function") {
    try {
      const [handle] = await globalThis.showOpenFilePicker({ types: jsonFileTypes });
      if (handle) await importFile(await handle.getFile(), handle);
      return;
    } catch (error) {
      if (error.name === "AbortError") return;
      if (error.name !== "SecurityError" && error.name !== "NotAllowedError") {
        showImportError(new Error("Не удалось открыть выбранный файл."));
        return;
      }
    }
  }
  ui.file.click();
}

for (const button of [ui.upload, ui["replace-upload"]]) {
  button.addEventListener("click", chooseInputFile);
}
ui.file.addEventListener("change", () => {
  const file = ui.file.files[0];
  ui.file.value = "";
  if (file) importFile(file);
});

const intake = ui["data-source"];
const dropOverlay = ui["file-drop-overlay"];
const isFileDrag = (event) => event.dataTransfer?.types.includes("Files");

function findDropTarget(event) {
  if (busy || ui.confirmation.open || ui["source-editor"].open ||
      event.target.closest?.(".rail")) return null;
  return dropOverlay;
}

function showDropTarget(target) {
  if (target) {
    const rail = document.querySelector(".rail").getBoundingClientRect();
    const topBar = matchMedia("(max-width: 1080px)").matches;
    dropOverlay.style.setProperty("--drop-top", `${topBar ? Math.max(0, rail.bottom) : 0}px`);
    dropOverlay.style.setProperty("--drop-left", `${topBar ? 0 : rail.right}px`);
  }
  dropOverlay.classList.toggle("is-active", target === dropOverlay);
}

function clearFileDrag() {
  document.removeEventListener("pointermove", clearFileDrag);
  showDropTarget(null);
}

function updateFileDrag(event) {
  // Prevent the browser from opening files dropped outside the upload area.
  event.preventDefault();
  // An external drag can end without a dragend event on the page.
  document.addEventListener("pointermove", clearFileDrag, { once: true });
  const target = findDropTarget(event);
  event.dataTransfer.dropEffect = target ? "copy" : "none";
  showDropTarget(target);
}

for (const type of ["dragenter", "dragover"]) {
  document.addEventListener(type, (event) => {
    if (isFileDrag(event)) updateFileDrag(event);
  });
}
document.addEventListener("dragleave", (event) => {
  if (!event.relatedTarget && isFileDrag(event)) clearFileDrag();
});
document.addEventListener("dragend", clearFileDrag);
document.addEventListener("visibilitychange", clearFileDrag);
document.addEventListener("keydown", (event) => {
  if (event.key === "Escape") clearFileDrag();
});
document.addEventListener("drop", async (event) => {
  if (!isFileDrag(event)) return;
  event.preventDefault();
  const target = findDropTarget(event);
  clearFileDrag();
  if (!target) return;
  const files = Array.from(event.dataTransfer.files);
  if (!files.length) return;
  if (files.length > 1) {
    showHome();
    showImportError(new Error("Перетащите один JSON-файл за раз."));
  } else {
    const item = Array.from(event.dataTransfer.items ?? []).find((entry) => entry.kind === "file");
    const handle = await item?.getAsFileSystemHandle?.().catch(() => null);
    await importFile(files[0], handle?.kind === "file" ? handle : null);
  }
  if (target === dropOverlay) intake.scrollIntoView({ block: "nearest" });
});

function loadExample(path, name) {
  ui["demo-menu"].open = false;
  ui["demo-menu"].querySelector("summary").focus();
  return run(async () => {
    const loaded = await api(path, { method: "POST", headers: { "X-Source-Name": encodeURIComponent(name) } });
    sourceFileHandle = null;
    showDataset(loaded, name);
  }, ui["import-error"]);
}

ui.demo.addEventListener("click", () => loadExample("demo", "Пример · Один склад"));
ui["warehouse-demo"].addEventListener("click", () => loadExample("demo-warehouses", "Пример · Три склада"));
document.addEventListener("click", (event) => {
  if (!ui["demo-menu"].contains(event.target)) ui["demo-menu"].open = false;
});
ui["demo-menu"].addEventListener("keydown", (event) => {
  if (event.key === "Escape" && ui["demo-menu"].open) {
    ui["demo-menu"].open = false;
    ui["demo-menu"].querySelector("summary").focus();
  }
});

let cancellationId = null;
ui.cancel.addEventListener("click", () => {
  const request = state.requests.find((item) => item.id === selectedId);
  cancellationId = request.id;
  ui["confirm-description"].textContent = "Материалы заявки " + cancellationId
    + " снова станут доступны. Приложение проверит, хватит ли их ожидающим заявкам.";
  ui["confirm-transfers"].hidden = !request.transfers?.length;
  ui.confirmation.returnValue = "";
  ui.confirmation.showModal();
});

ui.confirmation.addEventListener("close", () => {
  if (ui.confirmation.returnValue !== "cancel") return;
  const id = cancellationId;
  run(async () => {
    const { state: updated, change } = await api("cancel", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ id }),
    });
    state = updated;
    render();
    let message = "Резерв заявки " + change.id + " отменён.";
    if (change.newly_reserved.length > 0) {
      message += " Получили резерв " + change.newly_reserved.join(", ") + ".";
    } else {
      message += " Новых резервов нет.";
    }
    notify(ui.feedback, message);
    const selected = ui.requests.querySelector('button[aria-pressed="true"]');
    (selected ?? ui["request-search"]).focus();
  });
});

renderPage();
render();
run(async () => {
  const loaded = await api("state");
  showDataset(loaded, loaded?.source_name || "Текущий набор");
});
