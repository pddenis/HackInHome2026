"use strict";

const byId = (id) => document.getElementById(id);
const ui = Object.fromEntries([
  "upload", "replace-upload", "file", "feedback", "import-error",
  "intro", "navigation", "file-actions", "export", "data-source", "data-title", "data-description", "workspace",
  "file-drop-overlay",
  "queue-scroll", "requests", "stock", "stock-description", "detail-panel", "detail-title", "detail-context",
  "detail-status", "detail-note", "detail-available",
  "deficit-reasons", "deficit-reason-list",
  "detail-short-header", "detail-items", "cancel-panel", "cancel", "confirmation",
  "rebalance-confirmation", "rebalance-gained", "rebalance-lost",
  "confirm-description", "confirm-transfers", "status-filters", "request-search",
  "filter-material", "filter-warehouse-label", "filter-warehouse", "filter-count",
  "reset-filters", "queue-empty", "queue-empty-text", "empty-reset", "stock-location-label",
  "stock-location", "stock-search", "stock-scroll", "stock-empty",
  "transfer-plan", "transfer-items", "recalculate", "open-settings", "settings-dialog",
  "palette-options",
  "import-error-message", "import-error-details", "import-error-position", "import-error-field", "import-error-path",
  "storage-warning",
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
let state = null;
let selectedId = null;
let selectedStatus = "";
let busy = false;

function restorePalette() {
  let saved;
  try {
    saved = localStorage.getItem(palettePreference);
  } catch {
    return;
  }
  const choice = paletteOptions.find((option) => option.value === saved);
  if (choice) {
    choice.checked = true;
    document.documentElement.dataset.palette = choice.value;
  }
}

for (const choice of paletteOptions) {
  choice.addEventListener("change", () => {
    document.documentElement.dataset.palette = choice.value;
    try {
      localStorage.setItem(palettePreference, choice.value);
    } catch {
      // The palette still applies when browser storage is unavailable.
    }
  });
}
ui["open-settings"].addEventListener("click", () => {
  ui["settings-dialog"].showModal();
  paletteOptions.find((choice) => choice.checked)?.focus({ preventScroll: true });
});
ui["settings-dialog"].addEventListener("close", () => {
  ui["open-settings"].focus({ preventScroll: true });
});
restorePalette();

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
  api.workspaceID ??= openWorkspace();
  const workspace = await api.workspaceID;
  const headers = { ...options?.headers, "X-Workspace-ID": workspace };
  if (state?.revision) headers["X-Dataset-Revision"] = state.revision;
  let response;
  try {
    response = await fetch("/api/" + path, { ...options, headers });
  } catch {
    throw new Error("Сервер недоступен. Проверьте, что приложение запущено.");
  }
  const payload = await response.json();
  if (!response.ok) {
    throw Object.assign(new Error(payload.error || "Действие не выполнено."), { location: payload.location });
  }
  const latest = payload?.state ?? payload;
  if (latest?.revision) {
    const query = new URLSearchParams({ session: "1", workspace, revision: latest.revision });
    ui.export.href = "/api/export?" + query;
  }
  return payload;
}

async function openWorkspace() {
  const key = "material-reserve.workspace";
  let id;
  try { id = sessionStorage.getItem(key); } catch {}
  id ||= crypto.randomUUID();
  if (!(await claimWorkspace(id))) {
    // A duplicated tab can inherit sessionStorage from its opener.
    id = crypto.randomUUID();
    await claimWorkspace(id);
  }
  try { sessionStorage.setItem(key, id); } catch {}
  return id;
}

function claimWorkspace(id) {
  if (!navigator.locks) return Promise.resolve(true);
  return new Promise((resolve) => {
    navigator.locks.request("material-reserve.workspace." + id, { ifAvailable: true }, (lock) => {
      resolve(Boolean(lock));
      // The browser releases the lock when this page closes.
      if (lock) return new Promise(() => {});
    }).catch(() => resolve(true));
  });
}

async function run(action, errorTarget = ui.feedback) {
  if (busy) return;
  const previousFocus = document.activeElement;
  busy = true;
  const controls = [ui.upload, ui["replace-upload"], ui.cancel, ui.recalculate];
  for (const control of controls) control.disabled = true;
  if (errorTarget === ui["import-error"]) showImportError();
  try {
    await action();
  } catch (error) {
    if (errorTarget === ui["import-error"]) showImportError(error);
    else notify(errorTarget, error.message, true);
  } finally {
    busy = false;
    for (const control of controls) control.disabled = false;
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
  const queueScroll = ui["queue-scroll"];
  queueScroll.style.removeProperty("--imported-queue-height");
  render();
  if (loaded && !queueScroll.hidden) {
    const height = matchMedia("(width > 1080px)").matches
      ? queueScroll.getBoundingClientRect().height + "px"
      : "var(--queue-list-height)";
    queueScroll.style.setProperty("--imported-queue-height", height);
  }
  showImportError();
  notify(ui.feedback, "");
}

function formatWarehouseCount(count) {
  const forms = { one: "склад", few: "склада", many: "складов", other: "склада" };
  return number.format(count) + " " + forms[warehouseCount.select(count)];
}

function clearFilters() {
  selectedStatus = "";
  ui["request-search"].value = "";
  ui["filter-material"].value = "";
  ui["filter-warehouse"].value = "";
}

function render() {
  ui.intro.hidden = Boolean(state);
  ui.navigation.hidden = !state;
  ui["file-actions"].hidden = !state;
  ui.upload.hidden = Boolean(state);
  ui.workspace.hidden = !state;
  ui.export.hidden = !state;
  ui.recalculate.hidden = !state?.warehouses;
  const transfersEnabled = Boolean(state?.transfers_enabled);
  const calculationLabel = transfersEnabled ? "Вернуть расчёт без перевозок" : "Пересчитать с перевозками";
  ui.recalculate.textContent = transfersEnabled ? "Вернуть расчёт" : "Пересчитать";
  ui.recalculate.setAttribute("aria-label", calculationLabel);
  ui.recalculate.title = calculationLabel;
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
  if (!requests.some((request) => request.id === selectedId)) {
    selectedId = requests.find((request) => request.status === "waiting")?.id
      ?? requests[0]?.id ?? null;
  }
  ui["filter-count"].textContent = "Показано " + number.format(requests.length)
    + " из " + number.format(state.requests.length);
  ui["reset-filters"].disabled = !filtered;
  ui["queue-scroll"].hidden = requests.length === 0;
  ui["queue-empty"].hidden = requests.length > 0;
  ui["queue-empty-text"].textContent = filtered ? "Заявки по этим фильтрам не найдены." : "В наборе нет заявок.";
  ui["empty-reset"].hidden = !filtered;
  renderRequests(requests);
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
  const rows = materials.map(([code, free]) => {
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
  const available = request.available ?? state.free_stock;
  const availabilityLabel = request.available ? "Доступно" : (request.warehouse ? "Свободно всего" : "Свободно");
  ui["detail-available"].textContent = reserved ? "В резерве" : availabilityLabel;
  ui["detail-short-header"].hidden = !waiting;
  ui["cancel-panel"].hidden = !reserved;

  const rows = quantities(request.items).map(([code, needed]) => {
    const row = el("tr");
    row.append(el("td", code), el("td", needed));
    if (!cancelled) row.append(el("td", reserved ? needed : number.format(available[code])));
    if (waiting) {
      const shortage = Object.hasOwn(request.deficit, code) ? request.deficit[code] : 0;
      row.append(el("td", shortage > 0 ? number.format(shortage) : "—", shortage > 0 ? "deficit" : "quiet"));
    }
    return row;
  });
  ui["detail-items"].replaceChildren(...rows);
  const reasonLabels = {
    missing: "отсутствуют в остатках",
    reserved: "в действующих резервах",
    unreachable: state.transfers_enabled ? "на складах без разрешённой перевозки" : "на других складах",
    protected: "нужны заявкам склада-донора",
  };
  const reasons = Object.entries(request.deficit_reasons ?? {}).map(([code, details]) => {
    const text = Object.entries(details).map(([type, count]) => number.format(count) + " " + reasonLabels[type]);
    return el("li", code + " — " + text.join(", "));
  });
  ui["deficit-reason-list"].replaceChildren(...reasons);
  ui["deficit-reasons"].hidden = reasons.length === 0;
  ui["deficit-reasons"].open = false;

  const transfers = request.transfers ?? [];
  ui["transfer-plan"].hidden = transfers.length === 0;
  ui["transfer-items"].replaceChildren(...transfers.map((transfer) => {
    const row = el("tr");
    row.append(el("td", transfer.from), el("td", transfer.to),
      el("td", transfer.material), el("td", number.format(transfer.quantity), "number"));
    return row;
  }));
}

for (const button of statusButtons) {
  button.addEventListener("click", () => {
    selectedStatus = button.dataset.status;
    renderQueue();
  });
}
ui["request-search"].addEventListener("input", renderQueue);
ui["filter-material"].addEventListener("change", renderQueue);
ui["filter-warehouse"].addEventListener("change", renderQueue);
ui["stock-search"].addEventListener("input", renderStock);
ui["stock-location"].addEventListener("change", renderStock);
for (const button of [ui["reset-filters"], ui["empty-reset"]]) {
  button.addEventListener("click", () => {
    clearFilters();
    renderQueue();
    ui["request-search"].focus();
  });
}

function importFile(file) {
  return run(async () => {
    const loaded = await api("import", {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-Source-Name": encodeURIComponent(file.name) },
      body: file,
    }).catch((error) => {
      throw new Error(`Не удалось загрузить файл «${file.name}». ${error.message}`, { cause: error });
    });
    showDataset(loaded, file.name);
  }, ui["import-error"]);
}

for (const button of [ui.upload, ui["replace-upload"]]) {
  button.addEventListener("click", () => ui.file.click());
}
ui.file.addEventListener("change", () => {
  const file = ui.file.files[0];
  ui.file.value = "";
  if (file) importFile(file);
});

const intake = ui["data-source"];
const dropOverlay = ui["file-drop-overlay"];
const wideDropArea = matchMedia("(hover: hover) and (pointer: fine)");
const isFileDrag = (event) => event.dataTransfer?.types.includes("Files");

function findDropTarget(event) {
  if (busy || ui.confirmation.open || ui["rebalance-confirmation"].open || ui["settings-dialog"].open) return null;
  if (!wideDropArea.matches) return intake.contains(event.target) ? intake : null;
  const { left, right, top, bottom } = dropOverlay.getBoundingClientRect();
  const { clientX: x, clientY: y } = event;
  return x >= left && x < right && y >= top && y < bottom ? dropOverlay : null;
}

function showDropTarget(target) {
  dropOverlay.classList.toggle("is-active", target === dropOverlay);
  intake.classList.toggle("dragging-file", target === intake);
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
  const { files } = event.dataTransfer;
  if (!files.length) return;
  if (files.length > 1) {
    showImportError(new Error("Перетащите один JSON-файл за раз."));
  } else {
    await importFile(files[0]);
  }
  if (target === dropOverlay) intake.scrollIntoView({ block: "nearest" });
});

ui.recalculate.addEventListener("click", () => run(async () => {
  const restore = Boolean(state?.transfers_enabled);
  state = await api(restore ? "restore-local" : "recalculate", { method: "POST" });
  render();
  notify(ui.feedback, restore ? "Восстановлен расчёт без перевозок." : "Пересчёт с перевозками выполнен.");
}));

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
    if (change.proposal) {
      const { gained, lost } = change.proposal;
      ui["rebalance-gained"].textContent = "Получат резерв " + gained.join(", ") + ".";
      ui["rebalance-lost"].hidden = lost.length === 0;
      ui["rebalance-lost"].textContent = "Лишатся резерва " + lost.join(", ") + ".";
      ui["rebalance-confirmation"].returnValue = "";
      ui["rebalance-confirmation"].showModal();
    }
  });
});

ui["rebalance-confirmation"].addEventListener("close", () => {
  if (ui["rebalance-confirmation"].returnValue !== "apply") return;
  run(async () => {
    const { state: updated, change } = await api("rebalance", { method: "POST" });
    state = updated;
    render();
    notify(ui.feedback, "Резервы перераспределены. Получили резерв " + change.gained.join(", ") + ".");
  });
});

render();
run(async () => {
  const loaded = await api("state");
  showDataset(loaded, loaded?.source_name || "Текущий набор");
});
