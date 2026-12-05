"use strict";

const editor = ui["source-editor"];
const sourceForm = byId("source-form");
const editorMode = byId("editor-mode");
const editorFields = byId("editor-fields");
const editorError = byId("editor-error");
let draft;
let draftRevision;
let editorWarehouse = "";
let editorMaterial = "";
let editorRequest = -1;

function setEntry(record, key, value) {
  Object.defineProperty(record, key, { value, enumerable: true, configurable: true, writable: true });
}

function renameEntry(record, previous, next) {
  if (!Object.hasOwn(record, previous)) return;
  setEntry(record, next, record[previous]);
  delete record[previous];
}

function draftWarehouses() {
  return draft.warehouses ? Object.keys(draft.warehouses).sort() : [""];
}

function draftStocks() {
  return draft.warehouses ? Object.values(draft.warehouses) : [draft.stock];
}

function draftMaterials() {
  return [...new Set(draftStocks().flatMap((stock) => Object.keys(stock)))].sort();
}

function editorText(value, update) {
  const input = el("input");
  input.type = "text";
  input.value = value;
  if (update) input.addEventListener("input", () => update(input.value));
  return input;
}

function editorQuantity(value, min, update) {
  const input = el("input");
  input.type = "number";
  input.min = String(min);
  input.max = String(Number.MAX_SAFE_INTEGER);
  input.step = "1";
  input.required = true;
  input.value = String(value);
  input.addEventListener("input", () => {
    if (input.validity.valid) update(input.valueAsNumber);
  });
  return input;
}

function editorSelect(entries, value, update) {
  const select = el("select");
  select.replaceChildren(...entries.map(([key, title]) => new Option(title, key)));
  select.value = String(value);
  select.addEventListener("change", () => update(select.value));
  return select;
}

function editorField(label, control, extra = "") {
  const wrapper = el("label", "", "editor-field" + (extra ? " " + extra : ""));
  control.setAttribute("aria-label", label);
  wrapper.append(el("span", label), control);
  return wrapper;
}

function editorRow(...children) {
  const row = el("div", "", "editor-row");
  row.append(...children);
  return row;
}

function editorGroup(title, ...children) {
  const group = el("fieldset", "", "editor-group");
  group.append(el("legend", title), ...children);
  return group;
}

function editorAction(label, action, style = "secondary") {
  const button = el("button", label, "button " + style);
  button.type = "button";
  button.addEventListener("click", () => {
    try {
      action();
      notify(editorError, "");
      renderEditor();
    } catch (error) {
      notify(editorError, error.message);
    }
  });
  return button;
}

function newLabel(input, exists) {
  const value = input.value.trim();
  if (!value) throw new Error("Введите код.");
  if (exists(value)) throw new Error("Такой код уже используется.");
  return value;
}

function renderStockEditor() {
  const warehouses = draftWarehouses();
  if (!warehouses.includes(editorWarehouse)) editorWarehouse = warehouses[0];
  const warehouseEntries = warehouses.map((key) => [key, key || "Один склад"]);
  const warehouseName = editorText("");
  const warehouseButtons = [
    editorAction("Добавить склад", () => {
      const key = newLabel(warehouseName, (name) => warehouses.includes(name));
      if (!draft.warehouses) {
        const original = key === "Склад 1" ? "Склад 2" : "Склад 1";
        draft.warehouses = { [original]: draft.stock };
        delete draft.stock;
        for (const request of draft.requests) request.warehouse = original;
      }
      setEntry(draft.warehouses, key, {});
      editorWarehouse = key;
    }),
  ];
  if (draft.warehouses) {
    warehouseButtons.push(editorAction("Переименовать склад", () => {
      const key = newLabel(warehouseName, (name) => warehouses.includes(name));
      renameEntry(draft.warehouses, editorWarehouse, key);
      for (const request of draft.requests) {
        if (request.warehouse === editorWarehouse) request.warehouse = key;
      }
      editorWarehouse = key;
    }));
    if (warehouses.length > 1) {
      warehouseButtons.push(editorAction("Удалить склад", () => {
        if (draft.requests.some((request) => request.warehouse === editorWarehouse)) {
          throw new Error("Переназначьте заявки этого склада перед удалением.");
        }
        delete draft.warehouses[editorWarehouse];
        editorWarehouse = draftWarehouses()[0];
      }, "danger"));
    } else {
      warehouseButtons.push(editorAction("Перейти на один склад", () => {
        draft.stock = draft.warehouses[editorWarehouse];
        delete draft.warehouses;
        for (const request of draft.requests) delete request.warehouse;
        editorWarehouse = "";
      }));
    }
  }

  const stock = draft.warehouses ? draft.warehouses[editorWarehouse] : draft.stock;
  const materials = draftMaterials();
  if (!materials.includes(editorMaterial)) editorMaterial = materials[0] ?? "";
  const materialName = editorText("");
  const materialButtons = [editorAction("Добавить материал", () => {
    const code = newLabel(materialName, (value) => materials.includes(value));
    setEntry(stock, code, 0);
    editorMaterial = code;
  })];
  const stockRows = [];
  if (editorMaterial) {
    stockRows.push(editorRow(
      editorField("Материал", editorSelect(materials.map((code) => [code, code]), editorMaterial, (code) => {
        editorMaterial = code;
        renderEditor();
      })),
      editorField("Количество на складе", editorQuantity(Object.hasOwn(stock, editorMaterial) ? stock[editorMaterial] : 0,
        0, (value) => setEntry(stock, editorMaterial, value)), "quantity"),
    ));
    materialButtons.push(editorAction("Переименовать материал", () => {
      const code = newLabel(materialName, (value) => materials.includes(value));
      for (const inventory of draftStocks()) renameEntry(inventory, editorMaterial, code);
      for (const request of draft.requests) renameEntry(request.items, editorMaterial, code);
      editorMaterial = code;
    }), editorAction("Удалить материал", () => {
      if (draft.requests.some((request) => Object.hasOwn(request.items, editorMaterial))) {
        throw new Error("Удалите материал из заявок перед удалением из остатков.");
      }
      for (const inventory of draftStocks()) delete inventory[editorMaterial];
      editorMaterial = "";
    }, "danger"));
  }

  editorFields.replaceChildren(
    editorGroup("Склады",
      editorRow(editorField("Склад", editorSelect(warehouseEntries, editorWarehouse, (warehouse) => {
        editorWarehouse = warehouse;
        renderEditor();
      }))),
      editorRow(editorField("Код склада", warehouseName)),
      editorRow(...warehouseButtons),
    ),
    editorGroup("Материалы", ...stockRows,
      editorRow(editorField("Код материала", materialName)),
      editorRow(...materialButtons),
    ),
  );
}

function renderRequestEditor() {
  const requests = draft.requests;
  if (editorRequest < 0 || editorRequest >= requests.length) editorRequest = requests.length ? 0 : -1;
  const add = editorAction("Добавить заявку", () => {
    let n = 1;
    const ids = new Set(requests.map((request) => request.id));
    while (ids.has("R" + n)) n++;
    const request = { id: "R" + n, priority: 2, items: {} };
    if (draft.warehouses) request.warehouse = draftWarehouses()[0];
    requests.push(request);
    editorRequest = requests.length - 1;
  });
  if (editorRequest < 0) {
    editorFields.replaceChildren(editorGroup("Заявки", editorRow(add)));
    return;
  }

  const request = requests[editorRequest];
  const warehouseOptions = draftWarehouses().map((key) => [key, key]);
  const id = editorText(request.id, (value) => { request.id = value; });
  id.required = true;
  const fields = [
    editorField("Номер заявки", id),
    editorField("Приоритет", editorSelect([["1", "1"], ["2", "2"], ["3", "3"]], request.priority,
      (value) => { request.priority = Number(value); })),
  ];
  if (draft.warehouses) fields.push(editorField("Склад назначения", editorSelect(warehouseOptions, request.warehouse,
    (value) => { request.warehouse = value; })));

  const rows = Object.entries(request.items).sort(([a], [b]) => a.localeCompare(b)).map(([code, value]) => editorRow(
    el("span", code, "editor-material"),
    editorField(`Количество ${code}`, editorQuantity(value, 1, (quantity) => setEntry(request.items, code, quantity)), "quantity"),
    editorAction(`Удалить ${code}`, () => { delete request.items[code]; }, "danger"),
  ));
  const available = draftMaterials().filter((code) => !Object.hasOwn(request.items, code));
  if (available.length) {
    const choice = editorSelect(available.map((code) => [code, code]), available[0], () => {});
    rows.push(editorRow(editorField("Добавить позицию", choice),
      editorAction("Добавить позицию", () => setEntry(request.items, choice.value, 1))));
  } else if (!rows.length) {
    rows.push(el("p", "Добавьте материал в разделе «Склады и материалы»."));
  }

  editorFields.replaceChildren(
    editorGroup("Заявки",
      editorRow(editorField("Заявка", editorSelect(requests.map((item, index) => [index, item.id || "Без номера"]),
        editorRequest, (index) => { editorRequest = Number(index); renderEditor(); })), add,
        editorAction("Удалить заявку", () => { requests.splice(editorRequest, 1); }, "danger")),
      editorRow(...fields),
    ),
    editorGroup("Позиции заявки", ...rows),
  );
}

function renderEditor() {
  if (editorMode.value === "requests") renderRequestEditor();
  else renderStockEditor();
}

ui["open-editor"].addEventListener("click", () => run(async () => {
  const source = await api("source");
  draft = source.document;
  draftRevision = source.revision;
  editorWarehouse = "";
  editorMaterial = "";
  editorRequest = -1;
  editorMode.value = "stock";
  notify(editorError, "");
  renderEditor();
  editor.showModal();
  editorMode.focus();
}));
editorMode.addEventListener("change", () => { notify(editorError, ""); renderEditor(); });
byId("close-editor").addEventListener("click", () => editor.close());
sourceForm.addEventListener("submit", (event) => {
  event.preventDefault();
  notify(editorError, "");
  run(async () => {
    try {
      const updated = await api("edit", {
        method: "POST",
        headers: { "Content-Type": "application/json", "If-Match": draftRevision },
        body: JSON.stringify(draft),
      });
      showDataset(updated, ui["data-title"].textContent);
      editor.close();
      notify(ui.feedback, "Изменения применены. Чтобы записать их на диск, нажмите «Сохранить исходный JSON».");
    } catch (error) {
      const path = error.location?.path;
      notify(editorError, error.message + (path ? ` Поле ${path}.` : ""));
    }
  });
});

function downloadSource(content, name) {
  const url = URL.createObjectURL(new Blob([content], { type: "application/json" }));
  const link = el("a");
  link.href = url;
  link.download = name;
  link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

ui["save-source"].addEventListener("click", () => run(async () => {
  if (state?.source_writable) {
    const source = await api("source");
    const saved = await api("save-source", { method: "POST", headers: { "If-Match": source.revision } });
    notify(ui.feedback, `Исходный JSON сохранён в «${saved.name}».`);
    return;
  }
  const label = ui["data-title"].textContent;
  const name = label.toLowerCase().endsWith(".json") ? label : "material-reserve-input.json";
  let handle = sourceFileHandle;
  try {
    if (handle?.requestPermission && await handle.requestPermission({ mode: "readwrite" }) !== "granted") {
      handle = null;
    }
  } catch (error) {
    if (error.name === "AbortError") return;
    handle = null;
  }

  if (!handle && typeof globalThis.showSaveFilePicker === "function") {
    try {
      handle = await globalThis.showSaveFilePicker({ suggestedName: name, types: jsonFileTypes });
    } catch (error) {
      if (error.name === "AbortError") return;
      if (error.name !== "SecurityError" && error.name !== "NotAllowedError") throw error;
    }
  }

  const { document: source } = await api("source");
  const content = JSON.stringify(source, null, 2) + "\n";
  const saveCopy = () => {
    downloadSource(content, name);
    notify(ui.feedback, "Исходный JSON скачан. При необходимости замени им прежний файл.");
  };
  if (!handle) {
    saveCopy();
    return;
  }
  let writer;
  try {
    writer = await handle.createWritable();
    await writer.write(content);
    await writer.close();
  } catch (error) {
    await writer?.abort().catch(() => {});
    if (error.name === "NotAllowedError" || error.name === "SecurityError") {
      saveCopy();
      return;
    }
    throw error;
  }
  sourceFileHandle = handle;
  if (typeof rememberSourceHandle === "function") await rememberSourceHandle(handle);
  notify(ui.feedback, `Исходный JSON сохранён в «${handle.name}».`);
}));
