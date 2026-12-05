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
async function loadFixture(relativePath) {
  const file = path.join(__dirname, "..", relativePath);
  get("file").files = [Object.assign(new Blob([fs.readFileSync(file)]), { name: path.basename(file) })];
  get("file").listeners.change();
  await settle();
}
const rows = () => get("requests").children.map(row => row.children[0].children[0].textContent);
function enter(id, value, event = "change") {
  get(id).value = value;
  get(id).listeners[event]();
}
(async () => {
  await settle();
  assert.equal(get("workspace").hidden, true);
  assert.equal(get("export").hidden, true);
  await loadFixture("demo.json");
  assert.equal(get("data-title").textContent, "demo.json");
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
  assert.equal(get("data-title").textContent, "demo.json");
  assert.equal(rows().length, 4);

  await loadFixture("examples/demo-warehouses.json");
  assert.equal(get("recalculate").hidden, false);
  assert.equal(get("recalculate").disabled, false);
  assert.equal(get("transfer-plan").hidden, true);
  get("recalculate").click();
  await settle();
  assert.equal(get("recalculate").disabled, false);
  assert.equal(get("recalculate").textContent, "Вернуть расчёт");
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
  get("export").click();
  await settle();
  assert.ok(downloadURL);
  const output = await (await fetch(downloadURL)).json();
  assert.equal(output.requests.length, 4);
  assert.equal(output.warehouses.SOUTH.ONT, 1);

  await loadFixture("examples/demo-warehouse-classes.json");
  assert.equal(get("data-description").textContent, "4 склада");
  enter("request-search", "R104", "input");
  assert.deepEqual(get("detail-items").children[0].children.map(cell => cell.textContent),
    ["CABLE", "1", "0", "1"]);
  get("recalculate").click();
  await settle();
  assert.deepEqual(get("detail-items").children[0].children.map(cell => cell.textContent),
    ["CABLE", "1", "1"]);
  assert.deepEqual(get("transfer-items").children.map(row => row.children.map(cell => cell.textContent)),
    [["MID", "MAIN", "CABLE", "1"]]);
  get("recalculate").click();
  await settle();
  assert.equal(get("recalculate").textContent, "Пересчитать");
  assert.deepEqual(get("detail-items").children[0].children.map(cell => cell.textContent),
    ["CABLE", "1", "0", "1"]);
  assert.equal(get("transfer-plan").hidden, true);
  get("recalculate").click();
  await settle();
  enter("request-search", "R103", "input");
  assert.deepEqual(get("transfer-items").children.map(row => row.children.map(cell => cell.textContent)),
    [["WEST", "MAIN", "FIBER", "1"]]);
  enter("request-search", "R102", "input");
  assert.equal(get("detail-available").textContent, "Доступно");
  assert.deepEqual(get("detail-items").children[0].children.map(cell => cell.textContent),
    ["CLIP", "1", "0", "1"]);
  get("reset-filters").click();
  get("requests").children[0].click();
  assert.deepEqual(get("transfer-items").children.map(row => row.children.map(cell => cell.textContent)),
    [["NEAR", "MAIN", "CORD", "1"], ["MID", "MAIN", "ONT", "1"]]);
  get("cancel").click();
  get("confirmation").returnValue = "cancel";
  get("confirmation").listeners.close();
  await settle();
  assert.match(get("feedback").textContent, /R201, R301/);
  console.log("Demos, search and filters, failed import, classified transfers, cancellation and full export passed.");
})().catch(err => { console.error(err); process.exitCode = 1; });
