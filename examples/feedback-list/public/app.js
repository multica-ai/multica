const statusFilter = document.getElementById("statusFilter");
const categoryFilter = document.getElementById("categoryFilter");
const searchInput = document.getElementById("searchInput");
const resetBtn = document.getElementById("resetBtn");
const resultCount = document.getElementById("resultCount");
const feedbackRows = document.getElementById("feedbackRows");
const emptyState = document.getElementById("emptyState");

function escapeHtml(value) {
  return String(value)
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");
}

function statusClass(status) {
  return `badge-status-${status.toLowerCase().replaceAll(" ", "-")}`;
}

function priorityClass(priority) {
  return `badge-priority-${priority.toLowerCase()}`;
}

function currentQueryParams() {
  const params = new URLSearchParams();
  if (statusFilter.value !== "all") params.set("status", statusFilter.value);
  if (categoryFilter.value !== "all") params.set("category", categoryFilter.value);
  if (searchInput.value.trim()) params.set("q", searchInput.value.trim());
  return params;
}

async function render() {
  const params = currentQueryParams();
  const hasActiveFilters = [...params.keys()].length > 0;
  resetBtn.hidden = !hasActiveFilters;

  const query = params.toString();
  const response = await fetch(`/api/feedback${query ? `?${query}` : ""}`);
  const data = await response.json();

  resultCount.textContent = `Showing ${data.filteredCount} of ${data.total} items`;
  emptyState.hidden = data.items.length > 0;

  feedbackRows.innerHTML = data.items
    .map(
      (item) => `
      <tr>
        <td class="col-id">${escapeHtml(item.id)}</td>
        <td>
          <div class="item-title">${escapeHtml(item.title)}</div>
          <div class="item-notes">${escapeHtml(item.notes)}</div>
        </td>
        <td>
          <div class="customer-name">${escapeHtml(item.customer)}</div>
          <div class="customer-plan">${escapeHtml(item.plan)}</div>
        </td>
        <td><span class="badge badge-category">${escapeHtml(item.category)}</span></td>
        <td><span class="badge ${statusClass(item.status)}">${escapeHtml(item.status)}</span></td>
        <td><span class="badge ${priorityClass(item.priority)}">${escapeHtml(item.priority)}</span></td>
        <td class="col-votes">${item.votes}</td>
        <td class="col-date">${escapeHtml(item.created_at)}</td>
      </tr>
    `,
    )
    .join("");
}

statusFilter.addEventListener("change", render);
categoryFilter.addEventListener("change", render);
searchInput.addEventListener("input", render);
resetBtn.addEventListener("click", () => {
  statusFilter.value = "all";
  categoryFilter.value = "all";
  searchInput.value = "";
  render();
});

render();
