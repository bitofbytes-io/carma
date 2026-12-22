// Native links and forms also work without HTMX. Keep a single menu open.
function closeMenus(except) {
  document.querySelectorAll("details.menu[open]").forEach((menu) => {
    if (menu !== except) menu.open = false;
  });
}

document.addEventListener("keydown", (event) => {
  if (event.key === "Escape") {
    document.querySelector("details.menu[open] summary")?.focus();
    closeMenus();
  }
});

document.addEventListener("click", (event) => {
  closeMenus(event.target.closest(".menu"));
  if (event.target.closest("[data-print-history]")) window.print();
  if (event.target.closest("[data-sort]")) {
    document.getElementById("filter-options").open = true;
    document.getElementById("filter-sort").focus();
  }
  const row = event.target.closest(".record-row");
  if (
    row &&
    wide.matches &&
    !event.metaKey &&
    !event.ctrlKey &&
    !event.shiftKey &&
    !event.altKey
  ) {
    event.preventDefault();
    showRecord(row);
  }
});

const wide = window.matchMedia("(min-width: 711px)");
let pendingPreview;
async function showRecord(row) {
  const panel = document.getElementById("record-preview");
  if (!panel || !row || !wide.matches) return;
  pendingPreview?.abort();
  pendingPreview = new AbortController();
  const { signal } = pendingPreview;
  document
    .querySelector(".record-row[aria-current]")
    ?.removeAttribute("aria-current");
  row.setAttribute("aria-current", "true");
  panel.setAttribute("aria-busy", "true");
  try {
    const result = await fetch(row.href, {
      signal,
      headers: { "HX-Request": "true", "HX-Target": "record-preview" },
    });
    if (!result.ok || result.redirected || result.headers.has("HX-Redirect"))
      throw new Error("No preview");
    const html = await result.text();
    if (!signal.aborted) panel.innerHTML = html;
  } catch {
    if (signal.aborted) return;
    const link = document.createElement("a");
    link.href = row.href;
    link.textContent = "Open service record";
    panel.replaceChildren(link);
  } finally {
    if (!signal.aborted) panel.removeAttribute("aria-busy");
  }
}

function firstRecord() {
  const row = document.querySelector(".record-row");
  if (row?.getClientRects().length) showRecord(row);
}

wide.addEventListener("change", firstRecord);
// Live search uses the filters from the last response. Only Apply submits
// edits made in the popover. Keep the native GET form for non-JS browsers.
document.addEventListener("htmx:configRequest", (event) => {
  const form = event.target;
  if (!form.matches(".filters")) return;
  const menu = form.querySelector("#filter-options");
  if (event.detail.triggeringEvent?.type === "submit" && menu.open) return;
  const applied = new URLSearchParams(location.search);
  for (const field of menu.querySelectorAll("[name]")) {
    event.detail.parameters[field.name] = applied.get(field.name) ?? "";
  }
});
document.addEventListener(
  "toggle",
  (event) => {
    if (
      event.target.matches(".fold[open]") &&
      event.target.querySelector(".record-list")
    )
      firstRecord();
  },
  true,
);

document.addEventListener("htmx:afterSettle", (event) => {
  if (event.detail.target.id === "records-section") firstRecord();
  if (event.detail.target.id === "vehicle-identity") updatePrompt();
});

// Service details are real anchors so deep links work without JavaScript.
function selectTask() {
  const links = document.querySelectorAll(".schedule .entry");
  let active = links[0];
  for (const link of links) {
    link.removeAttribute("aria-current");
    if (link.hash === location.hash) active = link;
  }
  active?.setAttribute("aria-current", "true");
}
window.addEventListener("hashchange", selectTask);
selectTask();

document.addEventListener("change", async (event) => {
  const input = event.target;
  if (input.matches("[data-history-costs]")) input.form.submit();
  if (input.id !== "vehicle-photo") return;
  const canvas = document.querySelector(".upload-preview");
  canvas.hidden = true;
  const file = input.files[0];
  if (!file) return;
  input.form.elements.cover.value = "photo";
  try {
    const image = await createImageBitmap(file);
    if (file === input.files[0]) {
      canvas.width = Math.min(1300, image.width);
      canvas.height = Math.round(canvas.width / 3);
      const scale = Math.max(
        canvas.width / image.width,
        canvas.height / image.height,
      );
      const w = image.width * scale,
        h = image.height * scale;
      canvas
        .getContext("2d")
        .drawImage(
          image,
          (canvas.width - w) / 2,
          (canvas.height - h) / 2,
          w,
          h,
        );
      canvas.hidden = false;
    }
    image.close();
  } catch {
    // Some browsers cannot preview HEIC. The normal upload still works.
    if (file === input.files[0]) canvas.hidden = true;
  }
});

// Only appearance fields go into the prompt. No network calls or private
// identifiers, including VIN, registration, nickname, or notes.
function updateAutomaticCover(form) {
  const normalize = (field) =>
    form.elements[field].value.toLowerCase().replace(/[- ]/g, "");
  let model = normalize("model");
  if (model === "eclass" && normalize("trim").startsWith("e450"))
    model = "e450";
  const key = [form.elements.year.value, normalize("make"), model].join("/");
  const options = document
    .getElementById("cover-catalog")
    .content.querySelectorAll("[data-model]");
  const match = Array.from(options).find(
    (option) => option.dataset.model === key,
  );
  const fallback =
    form.querySelector(".existing-photo img") ||
    form.querySelector('[value="forest"] + img');
  document.getElementById("automatic").src = match?.dataset.url || fallback.src;
  updateCoverPreview(form);
}

function updateCoverPreview(form) {
  const selected =
    form.querySelector(".scenes input:checked + img") ||
    form.querySelector(".existing-photo img");
  if (selected) document.querySelector(".landscape img").src = selected.src;
}
document.addEventListener("change", (event) => {
  if (event.target.name === "cover") updateCoverPreview(event.target.form);
});

function updatePrompt() {
  const prompt = document.getElementById("image-prompt");
  if (!prompt) return;
  const form = prompt.form;
  updateAutomaticCover(form);
  const car = ["year", "make", "model", "trim"]
    .map((k) => form.elements[k].value.trim())
    .filter(Boolean)
    .join(" ");
  const color = document.getElementById("paint").value.trim();
  const place =
    document.getElementById("setting").value.trim() ||
    "a mountain lake at sunset";
  prompt.value =
    "Create a realistic 3:1 panoramic automotive photograph of a " +
    (color ? color + " " : "") +
    (car || "car") +
    " parked at " +
    place +
    ". Golden hour, cinematic light, natural reflections. Front three-quarter view facing left. " +
    "Fit the whole vehicle between 53% and 94% of the frame width, wheels on the ground. " +
    "Keep the left half dark and uncluttered for a title. No people, legible plates, text or watermarks.";
  document.getElementById("copy-status").textContent = "";
}

document.addEventListener("input", (event) => {
  if (event.target.matches("#paint, #setting, #vehicle-identity input"))
    updatePrompt();
});
document.getElementById("copy-prompt")?.addEventListener("click", async () => {
  const prompt = document.getElementById("image-prompt");
  const status = document.getElementById("copy-status");
  updatePrompt();
  try {
    await navigator.clipboard.writeText(prompt.value);
    status.textContent = "Copied";
  } catch {
    prompt.select();
    status.textContent = "Select Copy to copy this prompt.";
  }
});
updatePrompt();
firstRecord();
