const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const html = fs.readFileSync(path.join(__dirname, "..", "material-reserve-offline.html"), "utf8");

let downloadURL;
class Element {
  constructor(tag = "") {
    this.tag = tag;
    this.value = "";
    this.dataset = {};
    this.classList = { toggle() {} };
    this.style = { removeProperty() {}, setProperty() {} };
    this.listeners = {};
    this.children = [];
    this.attrs = {};
  }
  setAttribute(name, value) { this.attrs[name] = value; }
  append(...children) { this.children.push(...children); }
  replaceChildren(...children) { this.children = children; }
  addEventListener(event, callback) { this.listeners[event] = callback; }
  get rows() { return this.children; }
  focus() {}
  showModal() { this.open = true; }
  querySelector(selector) {
    for (const child of this.children) {
      if (selector === child.tag || (selector.startsWith("button[") && child.tag === "button" && child.attrs["aria-pressed"] === "true")) return child;
      const match = child.querySelector?.(selector);
      if (match) return match;
    }
  }
  querySelectorAll(selector) { return this.children.filter(child => child.tag === selector); }
  click() {
    if (this.download) downloadURL = this.href;
    this.listeners.click?.({ preventDefault() {} });
  }
}
const elements = new Map();
globalThis.Option = class { constructor(text, value) { Object.assign(this, { text, value }); } };
globalThis.document = {
  addEventListener() {},
  getElementById(id) {
    if (!elements.has(id)) elements.set(id, new Element());
    return elements.get(id);
  },
  createElement(tag) { return new Element(tag); },
  createTextNode(text) { return { textContent: text }; },
};
globalThis.matchMedia = () => ({ matches: false });
const get = (id) => document.getElementById(id);
get("demo-menu").append(new Element("summary"));
const harnessButtons = ["", "reserved", "waiting", "cancelled"].map(status => {
  const button = new Element("button");
  button.dataset.status = status;
  return button;
});
get("status-filters").append(...harnessButtons);
for (const [, source] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) {
  vm.runInThisContext(source);
}

const settle = async () => {
  while (vm.runInThisContext("busy")) await new Promise(setImmediate);
};
const rows = () => get("requests").children.map(row => row.children[0].children[0].textContent);
async function exportResult() {
  downloadURL = undefined;
  get("export").click();
  await settle();
  assert.ok(downloadURL);
  return (await fetch(downloadURL)).json();
}
const reference = (filename) =>
  JSON.parse(fs.readFileSync(path.join(__dirname, "..", "testdata", "reference", filename), "utf8"));
function enter(id, value, event = "change") {
  get(id).value = value;
  get(id).listeners[event]();
}
(async () => {
  await settle();
  assert.equal(get("workspace").hidden, true);
  assert.equal(get("export").hidden, true);
  get("demo").click();
  await settle();
  assert.equal(get("data-title").textContent, "Пример · Один склад");
  assert.deepEqual(rows(), ["R103", "R101", "R102", "R104"]);
  assert.equal(get("detail-title").textContent, "Заявка R102");
  enter("request-search", "r10", "input");
  enter("filter-material", "ADAPTER");
  harnessButtons[1].click();
  assert.deepEqual(rows(), ["R103", "R104"]);
  assert.equal(get("filter-count").textContent, "Показано 2 из 4");
  enter("request-search", "absent", "input");
  assert.equal(get("queue-empty").hidden, false);
  get("empty-reset").click();
  assert.equal(get("queue-empty").hidden, true);
  assert.equal(rows().length, 4);
  get("file").files = [Object.assign(new Blob(['{"stock":{"ONT":-4},"requests":[]}']), { name: "invalid.json" })];
  get("file").listeners.change();
  await settle();
  assert.equal(get("import-error").hidden, false);
  assert.equal(get("data-title").textContent, "Пример · Один склад");
  assert.equal(rows().length, 4);
  assert.deepEqual(await exportResult(), reference("expected_before_cancel.json"));

  get("requests").children[1].click();
  get("cancel").click();
  get("confirmation").returnValue = "cancel";
  get("confirmation").listeners.close();
  await settle();
  assert.deepEqual(await exportResult(), reference("expected_after_cancel_R101.json"));

  get("warehouse-demo").click();
  await settle();
  assert.equal(get("import-error").hidden, true);
  assert.equal(get("data-description").textContent, "3 склада");
  assert.deepEqual(get("filter-warehouse").children.map(option => option.value), ["", "MAIN", "NORTH", "SOUTH"]);
  enter("filter-warehouse", "SOUTH");
  assert.deepEqual(rows(), ["R104"]);
  get("reset-filters").click();
  enter("stock-location", "NORTH");
  assert.deepEqual(get("stock").children[1].children.map(c=>c.textContent), ["CORD", "1", "3"]);
  get("requests").children[1].click();
  assert.equal(get("detail-title").textContent, "Заявка R101");
  assert.deepEqual(get("transfer-items").children.map(row => row.children.map(cell => cell.textContent)),
    [["NORTH", "MAIN", "CORD", "2"], ["NORTH", "MAIN", "ONT", "3"]]);
  get("cancel").click();
  assert.equal(get("confirm-transfers").hidden, false);
  assert.match(get("confirm-description").textContent, /R101/);
  get("confirmation").returnValue = "cancel";
  get("confirmation").listeners.close();
  await settle();
  assert.match(get("feedback").textContent, /R102/);
  harnessButtons[3].click();
  assert.deepEqual(rows(), ["R101"]);
  const output = await exportResult();
  assert.equal(output.requests.length, 4);
  assert.equal(output.warehouses.SOUTH.ONT, 1);
  console.log("Both demos, search and filters, failed import, transfers, cancellation and full export passed.");
})().catch(err => { console.error(err); process.exitCode = 1; });
