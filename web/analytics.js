"use strict";

function summarizeRequests(requests) {
  const priorities = new Map();
  const shortages = new Map();
  const routes = new Map();
  let reserved = 0;
  let waiting = 0;
  let moved = 0n;

  for (const request of requests) {
    if (!priorities.has(request.priority)) {
      priorities.set(request.priority, { reserved: 0, waiting: 0, cancelled: 0 });
    }
    priorities.get(request.priority)[request.status]++;

    if (request.status === "waiting") {
      waiting++;
      for (const [material, quantity] of Object.entries(request.deficit)) {
        shortages.set(material, (shortages.get(material) ?? 0n) + BigInt(quantity));
      }
    }
    if (request.status === "reserved") {
      reserved++;
      for (const { from, to, quantity } of request.transfers ?? []) {
        const key = JSON.stringify([from, to]);
        const route = routes.get(key) ?? { from, to, quantity: 0n };
        route.quantity += BigInt(quantity);
        routes.set(key, route);
        moved += BigInt(quantity);
      }
    }
  }
  return { priorities, shortages, routes, reserved, waiting, moved };
}

function renderAnalytics() {
  const source = byId("analytics-source");
  source.hidden = !state;
  source.textContent = state ? ui["data-title"].textContent : "";
  byId("analytics-empty").hidden = Boolean(state);
  byId("analytics-content").hidden = !state;
  if (!state) return;

  const { priorities, shortages, routes, reserved, waiting, moved } = summarizeRequests(state.requests);
  const metrics = {
    reserved,
    waiting,
    warehouses: Object.keys(state.warehouses ?? {}).length || 1,
    transfers: moved,
  };
  for (const [name, value] of Object.entries(metrics)) {
    byId("analytics-" + name).textContent = number.format(value);
  }

  renderAnalysisList("priorities", [...priorities].sort(([first], [second]) => first - second), priorityRow);
  renderAnalysisList("shortages", [...shortages].sort(([a, first], [b, second]) =>
    compareQuantity(first, second) || a.localeCompare(b, "ru")),
  ([material, quantity]) => analysisRow(material, quantity));
  renderAnalysisList("routes", [...routes.values()].sort((first, second) =>
    compareQuantity(first.quantity, second.quantity) ||
    first.from.localeCompare(second.from, "ru") || first.to.localeCompare(second.to, "ru")),
  ({ from, to, quantity }) => analysisRow(from + " → " + to, quantity));
}

function compareQuantity(first, second) {
  if (first === second) return 0;
  return first > second ? -1 : 1;
}

function renderAnalysisList(name, rows, row) {
  const list = byId("analytics-" + name);
  byId("analytics-no-" + name).hidden = rows.length > 0;
  list.hidden = rows.length === 0;
  const visible = paginate("analytics-" + name, rows, renderAnalytics);
  list.replaceChildren(...visible.map(row));
}

function analysisRow(label, quantity) {
  const row = el("li");
  row.append(el("span", label), el("strong", number.format(quantity), "number"));
  return row;
}

function priorityRow([priority, counts]) {
  const labels = { reserved: "В резерве", waiting: "Ожидают", cancelled: "Отменены" };
  const row = el("li");
  const bar = el("div", "", "priority-bar");
  bar.setAttribute("aria-hidden", "true");
  const legend = el("div", "", "priority-legend");
  for (const [status, count] of Object.entries(counts)) {
    if (count > 0) {
      const segment = el("span", "", status);
      segment.style.flexGrow = String(count);
      bar.append(segment);
    }
    legend.append(el("span", labels[status] + " " + number.format(count), status));
  }
  row.append(el("h3", "Приоритет " + number.format(priority)), bar, legend);
  return row;
}
