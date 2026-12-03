document.addEventListener("DOMContentLoaded", () => {
  const topbarResize = "ResizeObserver" in window ? new window.ResizeObserver(([entry]) => {
    document.documentElement.style.setProperty("--topbar-height", `${entry.target.offsetHeight}px`);
  }) : null;
  const topbar = document.querySelector(".topbar");
  if (topbarResize && topbar) {
    document.documentElement.style.setProperty("--topbar-height", `${topbar.offsetHeight}px`);
    topbarResize.observe(topbar);
  }

  const sections = () => Array.from(document.querySelectorAll("details"));
  const sectionKey = (section) => section.dataset.transient !== undefined ? "" : section.dataset.foldKey || section.id;
  const profile = document.body.dataset.profile || "";
  const storageKey = profile ? `release-assistant:sections:${profile}` : "release-assistant:sections";
  const [appSession] = document.body.dataset.session.split(":");
  let sectionStates = {};
  try {
    const saved = JSON.parse(window.sessionStorage.getItem(storageKey));
    if (saved?.session === appSession && saved.sections && typeof saved.sections === "object" && !Array.isArray(saved.sections)) {
      sectionStates = saved.sections;
    }
  } catch {}

  let restoreLogOnOpen;
  let refreshDashboardNow;
  const hasShortRefresh = (tab) => tab === "retest-queue" || tab === "component-releases";
  let activeTab = document.body.dataset.activeTab || "component-prs";
  const tabURL = (tab) => profile ? `/?release=${encodeURIComponent(profile)}&tab=${tab}` : `/?tab=${tab}`;
  const tabKey = `release-assistant:tab:${appSession}:${profile}`;
  const restoringTab = profile && !new URLSearchParams(window.location.search).has("tab");
  if (restoringTab) {
    try {
      activeTab = window.sessionStorage.getItem(tabKey) || activeTab;
    } catch {}
  }
  const tabLinks = () => Array.from(document.querySelectorAll("[data-workflow-tab]"));
  const activateTab = (tab, historyMode = "") => {
    const links = tabLinks();
    const current = links.find((link) => link.dataset.workflowTab === tab);
    if (!current) {
      if (tab === "rc-vulnerabilities") activateTab("acs-rcs", "replaceState");
      return;
    }
    const openingComponent = current.dataset.componentPrTab !== undefined && activeTab !== tab;
    const openingLog = tab === "activity" && activeTab !== tab;
    const refreshOnOpen = activeTab !== tab && hasShortRefresh(tab);
    activeTab = tab;
    document.body.dataset.activeTab = tab;
    for (const link of links) {
      const selected = link.dataset.workflowTab === tab;
      link.setAttribute("aria-selected", selected ? "true" : "false");
      link.setAttribute("tabindex", selected ? "0" : "-1");
    }
    for (const panel of document.querySelectorAll("[data-workflow-panel]")) panel.hidden = panel.dataset.workflowPanel !== tab;
    if (openingLog) restoreLogOnOpen?.();
    if (refreshOnOpen) refreshDashboardNow?.();
    // Shared forms return to the activity the reader is using.
    for (const input of document.querySelectorAll("#configuration-panel input[name=tab], #retry-settings input[name=tab], .release-activation input[name=tab]")) input.value = tab;
    if (profile) {
      try {
        window.sessionStorage.setItem(tabKey, tab);
      } catch {}
    }
    if (historyMode) window.history[historyMode](null, "", tabURL(tab));
    if (openingComponent && historyMode === "pushState") {
      document.getElementById(current.getAttribute("aria-controls"))?.scrollIntoView?.({ block: "start" });
    }
  };
  const revealTab = (element) => {
    const panel = element?.closest?.("[data-workflow-panel]");
    if (panel && panel.dataset.workflowPanel !== activeTab) {
      const hash = window.location.hash;
      activateTab(panel.dataset.workflowPanel, "replaceState");
      if (hash) window.history.replaceState(null, "", `${tabURL(activeTab)}${hash}`);
    }
  };
  document.addEventListener("keydown", (event) => {
    const link = event.target.closest("[data-workflow-tab]");
    if (!link || !["ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) return;
    const links = tabLinks();
    const index = links.indexOf(link);
    const next = event.key === "Home" ? 0 : event.key === "End" ? links.length - 1 : (index + (["ArrowRight", "ArrowDown"].includes(event.key) ? 1 : -1) + links.length) % links.length;
    event.preventDefault();
    activateTab(links[next].dataset.workflowTab, "pushState");
    links[next].focus();
  });
  window.addEventListener("popstate", () => activateTab(new URLSearchParams(window.location.search).get("tab") || (document.body.dataset.configured === "false" ? "settings" : "component-prs")));
  if (!tabLinks().some((link) => link.dataset.workflowTab === activeTab)) activeTab = document.body.dataset.activeTab;
  activateTab(activeTab, restoringTab ? "replaceState" : "");

  const restoreSection = (section) => {
    const key = sectionKey(section);
    if (typeof sectionStates[key] === "boolean") section.open = sectionStates[key];
  };
  sections().forEach(restoreSection);
  const saveSections = () => {
    for (const section of sections()) {
      const key = sectionKey(section);
      if (key) sectionStates[key] = section.open;
    }
    try {
      window.sessionStorage.setItem(storageKey, JSON.stringify({ session: appSession, sections: sectionStates }));
      return true;
    } catch {
      return false;
    }
  };
  document.addEventListener("toggle", saveSections, true);
  window.addEventListener("pagehide", saveSections);
  document.addEventListener("submit", saveSections);

  const openSection = (section) => {
    revealTab(section);
    if (section && section.tagName === "DETAILS") {
      section.open = true;
      saveSections();
    }
  };
  document.addEventListener("click", (event) => {
    const remove = event.target.closest("[data-confirm-remove]");
    if (remove) {
      document.getElementById(remove.getAttribute("aria-controls")).showModal();
      return;
    }
    const tab = event.target.closest("[data-workflow-tab]");
    if (tab?.dataset?.workflowTab && !event.ctrlKey && !event.metaKey && !event.shiftKey && !event.altKey && (!event.button || event.button === 0)) {
      event.preventDefault();
      activateTab(tab.dataset.workflowTab, "pushState");
      const drawer = tab.closest(".sidebar:popover-open");
      if (drawer) {
        drawer.hidePopover();
        document.getElementById(tab.getAttribute("aria-controls")).focus();
      }
      return;
    }
    const link = event.target.closest("[data-open-section]");
    if (link && !event.ctrlKey && !event.metaKey && !event.shiftKey && !event.altKey) {
      const section = document.getElementById(link.hash.slice(1));
      if (section) {
        const menu = link.closest?.("details.header-menu");
        if (menu) menu.open = false;
        openSection(section);
        event.preventDefault();
        if (window.history) window.history.replaceState(null, "", `${tabURL(activeTab)}${link.hash}`);
        section.scrollIntoView?.({ block: "start" });
      }
    }
  });
  window.addEventListener("hashchange", () => openSection(document.getElementById(window.location.hash.slice(1))));
  const linkedSection = document.getElementById(window.location.hash.slice(1));
  revealTab(linkedSection);
  if (linkedSection && !Object.hasOwn(sectionStates, sectionKey(linkedSection))) openSection(linkedSection);

  document.body.dataset.copyEnabled = "true";
  const copyTimers = new WeakMap();
  document.addEventListener("click", async (event) => {
    const button = event.target.closest?.("[data-copy-text]");
    if (button?.dataset?.copyText === undefined) return;
    const block = button.closest(".copyable-text");
    const status = block.querySelector("[data-copy-status]");
    window.clearTimeout(copyTimers.get(status));
    try {
      const value = block.querySelector("[data-copy-value]") || block.querySelector("pre code");
      const clipboard = window.navigator.clipboard;
      if (button.dataset.copyLinks === undefined) {
        await clipboard.writeText(value.textContent);
      } else {
        const plain = value.cloneNode(true);
        for (const link of plain.querySelectorAll("a[href]")) link.after(` (${link.href})`);
        try {
          await clipboard.write([new window.ClipboardItem({
            "text/plain": new window.Blob([plain.textContent], { type: "text/plain" }),
            "text/html": new window.Blob([value.innerHTML.replaceAll("\n", "<br>")], { type: "text/html" }),
          })]);
        } catch {
          await clipboard.writeText(plain.textContent);
        }
      }
      status.textContent = "Copied";
    } catch {
      status.textContent = "Select and copy the text manually.";
    }
    window.clearTimeout(copyTimers.get(status));
    copyTimers.set(status, window.setTimeout(() => { status.textContent = ""; }, 2500));
  });

  const retestSearch = document.getElementById("retest-search");
  const retestFilterKey = `release-assistant:retest-search:${document.body.dataset.session}`;
  let updateRetestControls;
  const filterRetests = () => {
    if (!retestSearch) return;
    document.getElementById("retest-filter").hidden = false;
    const query = retestSearch.value.trim().toLowerCase();
    let visible = false;
    for (const bucket of document.querySelectorAll("[data-retest-bucket]")) {
      let visibleBucket = false;
      for (const group of bucket.querySelectorAll("[data-retest-group]")) {
        const targetMatches = group.dataset.retestGroup.toLowerCase().includes(query);
        let visibleGroup = false;
        for (const row of group.querySelectorAll("[data-retest-row]")) {
          row.hidden = !targetMatches && !row.dataset.retestRow.toLowerCase().includes(query);
          visibleGroup ||= !row.hidden;
        }
        group.hidden = !visibleGroup;
        visibleBucket ||= visibleGroup;
      }
      const emptyBucket = bucket.querySelector("[data-retest-empty]");
      if (emptyBucket) emptyBucket.hidden = visibleBucket;
      bucket.hidden = !visibleBucket && query !== "";
      visible ||= visibleBucket;
    }
    const emptySearch = document.getElementById("retest-no-matches");
    if (emptySearch) emptySearch.hidden = visible || query === "";
    updateRetestControls?.();
  };
  if (retestSearch) {
    try { retestSearch.value = window.sessionStorage.getItem(retestFilterKey) || ""; } catch {}
    retestSearch.addEventListener("input", () => {
      try { window.sessionStorage.setItem(retestFilterKey, retestSearch.value); } catch {}
      filterRetests();
    });
    filterRetests();
  }

  const activityLog = document.getElementById("activity-log");
  const activityError = document.getElementById("activity-refresh-error");
  const jumpToLatest = document.getElementById("activity-jump-latest");
  if (activityLog && activityError) {
    const scrollKey = "release-assistant:activity-scroll";
    let scrollState = { top: 0, follow: true };
    try {
      const saved = JSON.parse(window.sessionStorage.getItem(scrollKey));
      if (saved && Number.isFinite(saved.top) && saved.top >= 0 && typeof saved.follow === "boolean") scrollState = saved;
    } catch {}
    const updateActivityJump = () => {
      if (jumpToLatest) jumpToLatest.hidden = scrollState.follow || activityLog.clientHeight === 0;
    };
    const restoreActivityScroll = () => {
      if (activityLog.clientHeight > 0) activityLog.scrollTop = scrollState.follow ? activityLog.scrollHeight : scrollState.top;
      updateActivityJump();
    };
    const saveActivityScroll = () => {
      if (activityLog.clientHeight === 0) return;
      scrollState = {
        top: activityLog.scrollTop,
        follow: activityLog.scrollHeight - activityLog.scrollTop - activityLog.clientHeight <= 1,
      };
      updateActivityJump();
      try { window.sessionStorage.setItem(scrollKey, JSON.stringify(scrollState)); } catch {}
    };
    jumpToLatest?.addEventListener("click", () => {
      activityLog.scrollTop = activityLog.scrollHeight;
      activityLog.focus({ preventScroll: true });
      saveActivityScroll();
    });
    activityLog.addEventListener("scroll", saveActivityScroll);
    window.addEventListener("pagehide", saveActivityScroll);
    restoreLogOnOpen = restoreActivityScroll;
    restoreActivityScroll();
    const refreshActivity = async () => {
      try {
        if (document.hidden) return;
        const response = await fetch("/activity", { cache: "no-store", signal: AbortSignal.timeout(5_000) });
        if (!response.ok) throw new Error("Activity request failed");
        const text = await response.text();
        if (activityLog.textContent !== text) {
          saveActivityScroll();
          activityLog.textContent = text;
          restoreActivityScroll();
        }
        activityError.hidden = true;
      } catch {
        activityError.textContent = "Cannot refresh the activity log. Check whether the assistant is still running.";
        activityError.hidden = false;
      } finally {
        window.setTimeout(refreshActivity, 2_000);
      }
    };
    refreshActivity();
  }

  document.addEventListener("change", (event) => {
    if (event.target.matches("form[data-autosubmit] input[type=checkbox]")) event.target.form.requestSubmit();
  });

  const version = document.querySelector('input[name="version"]');
  const scanner = document.querySelector("[data-scanner-fields]");
  if (version && scanner) {
    const update = () => {
      const value = version.value.trim();
      scanner.hidden = value !== "" && !value.startsWith("4.");
    };
    version.addEventListener("input", update);
    update();
  }

  document.querySelectorAll("[data-component-config]").forEach((component) => {
    const repo = component.querySelector('input[name$="_repo"]');
    const stream = component.querySelector("[data-release-stream]");
    const branch = component.querySelector("[data-release-branch]");
    const configured = component.dataset;
    const update = () => {
      branch.value = configured.configuredBranch && repo.value === configured.configuredRepo &&
        (stream.value === configured.configuredStream || configured.configuredStream === "")
        ? configured.configuredBranch
        : stream.value ? `release-${stream.value}` : "";
    };
    repo.addEventListener("input", update);
    stream.addEventListener("input", update);
  });

  const configForm = document.querySelector("form[data-saved-config]");
  const confirmation = document.getElementById("configuration-saved");
  if (confirmation && configForm) {
    window.history.replaceState(null, "", tabURL("settings"));
    configForm.addEventListener("input", () => confirmation.remove(), { once: true });
  }
  const setupState = document.getElementById("setup-state");
  if (configForm && setupState && document.body.dataset.configured === "true") {
    const saved = new URLSearchParams(configForm.dataset.savedConfig);
    const fields = Array.from(configForm.querySelectorAll("input:not([type=hidden]):not([readonly])"));
    const updateSetupState = () => {
      setupState.hidden = fields.every(field => (field.type === "checkbox" && !field.checked ? "" : field.value) === (saved.get(field.name) || ""));
    };
    configForm.addEventListener("input", updateSetupState);
    configForm.addEventListener("change", updateSetupState);
    updateSetupState();
  }

  const dashboard = document.getElementById("live-dashboard");
  const refreshStatus = document.getElementById("dashboard-refresh-status");
  if (!dashboard || !refreshStatus) {
    if (document.body.dataset.home === "true") {
      const refreshHome = async () => {
        try {
          if (document.hidden || document.querySelector(".release-remove-dialog[open]")) return;
          const response = await fetch("/", { cache: "no-store", signal: AbortSignal.timeout(5_000) });
          if (!response.ok) return;
          const incoming = new DOMParser().parseFromString(await response.text(), "text/html");
          for (const selector of [".topbar", ".release-list", ".workflow-tabs"]) {
            const current = document.querySelector(selector);
            const next = incoming.querySelector(selector);
            if (current && next && !current.contains(document.activeElement) &&
                !current.querySelector("details[open], dialog[open]") && current.innerHTML !== next.innerHTML) {
              current.replaceWith(next);
              if (selector === ".topbar" && topbarResize) {
                topbarResize.unobserve(current);
                topbarResize.observe(next);
              }
            }
          }
        } catch {
          // The next refresh can recover after a brief interruption.
        } finally {
          window.setTimeout(refreshHome, 5_000);
        }
      };
      window.setTimeout(refreshHome, 5_000);
    }
    return;
  }

  const editedControls = new WeakSet();
  if (retestSearch) editedControls.add(retestSearch);
  const rememberEdit = (event) => editedControls.add(event.target);
  document.addEventListener("input", rememberEdit, true);
  document.addEventListener("change", rememberEdit, true);
  let submitting = false;
  let dashboardRevision = 0;
  const pendingRetests = new Set();
  const pendingRetestBatches = new Set();
  const retestID = (form) => form.querySelector('input[name="queue_id"]').value;
  const batchPending = (node) => pendingRetestBatches.has(node.closest("[data-retest-group]")?.dataset.liveKey);
  const batchRetestForms = (form) => {
    const group = form.closest("[data-retest-group]");
    const rowForms = group.querySelectorAll("[data-retest-send]");
    const formsByID = new Map(Array.from(rowForms, (rowForm) => [retestID(rowForm), rowForm]));
    return Array.from(form.querySelectorAll('input[name="queue_id"]'), (input) => formsByID.get(input.value));
  };
  const eligibleRetestForms = () => Array.from(dashboard.querySelectorAll("[data-retest-send]"))
    .filter((form) => !form.closest("[hidden]") && !form.querySelector("button").disabled);
  updateRetestControls = () => {
    for (const form of dashboard.querySelectorAll("[data-retest-send]")) {
      const button = form.querySelector("button");
      const row = form.closest("[data-retest-row]");
      button.disabled = button.hasAttribute("data-retest-unavailable") || pendingRetests.has(row.dataset.liveKey) || batchPending(form);
    }
    for (const form of dashboard.querySelectorAll("[data-retest-send-batch]")) {
      const pending = batchPending(form);
      form.querySelector("button").disabled = pending || batchRetestForms(form)
        .some((rowForm) => !rowForm || rowForm.querySelector("button").disabled);
      form.querySelector("[data-retest-batch-label]").hidden = pending;
      form.querySelector("[data-retest-batch-sending]").hidden = !pending;
    }
    const button = document.getElementById("retest-send-all");
    if (!button) return;
    button.hidden = false;
    button.disabled = eligibleRetestForms().length === 0;
  };
  updateRetestControls();

  const sendRetests = async (forms, batchForm) => {
    if (!forms.length) return;
    const requestForm = batchForm || forms[0];
    const data = new URLSearchParams(new FormData(requestForm));
    const batchGroup = batchForm?.closest("[data-retest-group]");
    const batchResult = batchGroup?.querySelector("[data-retest-batch-result]");
    if (batchGroup) {
      pendingRetestBatches.add(batchGroup.dataset.liveKey);
      batchResult.textContent = "";
    } else {
      data.delete("queue_id");
    }
    const rows = forms.map((form) => {
      const row = form.closest("[data-retest-row]");
      const id = retestID(form);
      if (!batchForm) data.append("queue_id", id);
      pendingRetests.add(row.dataset.liveKey);
      const buttons = Array.from(row.querySelectorAll("button:not(:disabled)"));
      for (const button of buttons) button.disabled = true;
      row.querySelector("[data-retest-sending]").hidden = false;
      row.querySelector("[data-retest-result]").textContent = "";
      return { row, id, buttons };
    });
    updateRetestControls();
    let results;
    try {
      const response = await fetch(requestForm.getAttribute("action"), {
        method: "POST", headers: { Accept: "application/json" }, body: data,
      });
      if (!response.ok) throw new Error("Queue request failed");
      results = await response.json();
    } catch {}
    const unknownResult = "Could not confirm the result. Check the Queue log before retrying.";
    if (batchGroup) {
      pendingRetestBatches.delete(batchGroup.dataset.liveKey);
      batchResult.textContent = results?.[rows[0].id] ?? unknownResult;
    }
    for (const { row, id, buttons } of rows) {
      pendingRetests.delete(row.dataset.liveKey);
      if (results?.[id] === "") {
        row.remove();
      } else {
        row.querySelector("[data-retest-sending]").hidden = true;
        if (!batchForm) row.querySelector("[data-retest-result]").textContent = results?.[id] || unknownResult;
        for (const button of buttons) button.disabled = false;
      }
    }
    dashboardRevision++;
    filterRetests();
    refreshDashboardNow();
  };
  const findPinningPR = async (form) => {
    const button = form.querySelector("button");
    if (button.disabled) return;
    const status = document.getElementById("pinning-search-progress");
    const body = new URLSearchParams(new FormData(form));
    button.disabled = true;
    status.textContent = status.dataset.pendingText;
    submitting = true;
    try {
      const response = await fetch(form.getAttribute("action"), { method: "POST", body, redirect: "manual" });
      if (response.type !== "opaqueredirect") throw new Error("Pinning PR search failed");
      window.location.reload();
    } catch {
      status.textContent = "Could not complete the pinning PR search. Try again.";
      button.disabled = false;
      submitting = false;
    }
  };
  const saveCheckReview = async (form) => {
    const select = form.elements.namedItem("review");
    if (select.disabled) return;
    const feedback = form.querySelector("[data-check-review-feedback]");
    const body = new URLSearchParams(new FormData(form));
    const previous = select.dataset.savedReview || "to-do";
    form.setAttribute("aria-busy", "true");
    select.disabled = true;
    feedback.classList.remove("error-text");
    feedback.textContent = "Saving…";
    try {
      const response = await fetch(form.action, {
        method: "POST", body, headers: { Accept: "application/json" }, signal: AbortSignal.timeout(5_000),
      });
      if (!response.ok) throw new Error("Check review save failed");
      select.dataset.savedReview = select.value;
      feedback.textContent = "Saved";
    } catch {
      select.value = previous;
      feedback.classList.add("error-text");
      feedback.textContent = "Could not save this decision. Refresh and try again.";
    } finally {
      form.removeAttribute("aria-busy");
      select.disabled = false;
      dashboardRevision++;
    }
  };
  document.addEventListener("change", (event) => {
    if (event.target.matches("form[data-check-review] select[name=review]")) event.target.form.requestSubmit();
  });
  document.addEventListener("submit", (event) => {
    const form = event.target;
    if (form.matches?.("[data-retest-send-batch]")) {
      event.preventDefault();
      if (!form.querySelector("button").disabled) void sendRetests(batchRetestForms(form), form);
    } else if (form.matches?.("[data-retest-send]")) {
      event.preventDefault();
      if (!form.querySelector("button").disabled) void sendRetests([form]);
    } else if (form.matches?.("[data-pinning-search]")) {
      event.preventDefault();
      void findPinningPR(form);
    } else if (form.matches?.("[data-check-review]")) {
      event.preventDefault();
      void saveCheckReview(form);
    } else {
      submitting = true;
    }
  });
  document.addEventListener("click", (event) => {
    const button = event.target.closest?.("#retest-send-all");
    if (button && !button.disabled) void sendRetests(eligibleRetestForms());
  });
  window.addEventListener("pageshow", () => { submitting = false; });

  const nodeKey = (node) => {
    if (node.nodeType !== 1) return "";
    const id = node.getAttribute("id");
    if (id || node.dataset.liveKey || node.dataset.foldKey) return id || node.dataset.liveKey || node.dataset.foldKey;
    if (node.tagName === "INPUT") return `${node.type}:${node.name}`;
    // Form identity binds local edits to the exact target and proposed action.
    if (node.tagName === "FORM") return JSON.stringify(Array.from(node.querySelectorAll('input[type="hidden"]'))
      .filter((input) => !["csrf", "generation", "tab"].includes(input.name))
      .map((input) => [input.name, input.value]));
    return "";
  };
  const patch = (current, incoming) => {
    if (current.nodeType !== 1) {
      if (current.nodeValue !== incoming.nodeValue) current.nodeValue = incoming.nodeValue;
      return;
    }
    if (current.hasAttribute("data-live-preserve") || pendingRetests.has(current.dataset.liveKey) ||
        (current.hasAttribute("data-check-review") && current.hasAttribute("aria-busy")) ||
        (current.hasAttribute("data-retest-header") && batchPending(current))) return;
    const keepInput = current.tagName === "INPUT" && editedControls.has(current) && !incoming.disabled;
    const value = current.value;
    const checked = current.checked;
    for (const attribute of Array.from(current.attributes)) {
      if (current.tagName === "DETAILS" && attribute.name === "open") continue;
      if (!incoming.hasAttribute(attribute.name)) current.removeAttribute(attribute.name);
    }
    for (const attribute of incoming.attributes) {
      if (current.tagName === "DETAILS" && attribute.name === "open") continue;
      if (current.getAttribute(attribute.name) !== attribute.value) current.setAttribute(attribute.name, attribute.value);
    }
    if (current.tagName === "INPUT") {
      current.checked = keepInput ? checked : incoming.checked;
      const nextValue = keepInput ? value : incoming.value;
      if (current.value !== nextValue) current.value = nextValue;
    }
    const keyed = new Map(Array.from(current.childNodes).filter(nodeKey).map((node) => [nodeKey(node), node]));
    let cursor = current.firstChild;
    for (const next of incoming.childNodes) {
      const key = nodeKey(next);
      let match = key ? keyed.get(key) : cursor;
      if (match && (match.nodeType !== next.nodeType || match.nodeName !== next.nodeName || nodeKey(match) !== key)) match = null;
      if (!match) {
        match = next.cloneNode(true);
        if (match.nodeType === 1) {
          if (match.tagName === "DETAILS") restoreSection(match);
          match.querySelectorAll("details").forEach(restoreSection);
        }
        current.insertBefore(match, cursor);
      } else {
        if (match !== cursor) current.insertBefore(match, cursor);
        patch(match, next);
      }
      cursor = match.nextSibling;
    }
    while (cursor) {
      const removed = cursor;
      cursor = cursor.nextSibling;
      removed.remove();
    }
    if (current.tagName === "SELECT" && current.matches("form[data-check-review] select[name=review]")) {
      current.value = incoming.value;
    }
  };

  let dashboardRefreshing = false;
  let dashboardTimer;
  let lastUpdated = "";
  const relativeTime = new Intl.RelativeTimeFormat("en", { numeric: "always" });
  const updateFinalCheckSyncAge = () => {
    if (activeTab !== "acs-release" || document.hidden) return;
    const time = document.getElementById("final-check-sync-age");
    if (!time) return;
    const seconds = Math.max(0, Math.floor((Date.now() - Date.parse(time.getAttribute("datetime"))) / 1000));
    const age = seconds < 60 ? relativeTime.format(-seconds, "second")
      : seconds < 3600 ? relativeTime.format(-Math.floor(seconds / 60), "minute")
        : relativeTime.format(-Math.floor(seconds / 3600), "hour");
    if (time.textContent !== age) time.textContent = age;
  };
  window.setInterval(updateFinalCheckSyncAge, 1000);
  updateFinalCheckSyncAge();
  const refreshDashboard = async () => {
    if (dashboardRefreshing) return;
    dashboardRefreshing = true;
    const revision = dashboardRevision;
    try {
      if (document.hidden || submitting) return;
      const response = await fetch(tabURL(activeTab), { cache: "no-store", signal: AbortSignal.timeout(5_000) });
      if (!response.ok) throw new Error("Dashboard request failed");
      const incoming = new DOMParser().parseFromString(await response.text(), "text/html");
      const nextDashboard = incoming.getElementById("live-dashboard");
      if (!nextDashboard) throw new Error("Dashboard response is incomplete");
      if (incoming.body.dataset.session !== document.body.dataset.session) {
        throw new Error("Release configuration changed. Reload the page to continue.");
      }
      if (document.hidden || submitting || revision !== dashboardRevision) return;
      saveSections();
      const active = document.activeElement;
      const scrollX = window.scrollX;
      const scrollY = window.scrollY;
      patch(document.querySelector("header"), incoming.querySelector("header"));
      patch(dashboard, nextDashboard);
      activateTab(activeTab);
      updateFinalCheckSyncAge();
      filterRetests();
      if (active && active.isConnected && document.activeElement !== active) active.focus({ preventScroll: true });
      window.scrollTo(scrollX, scrollY);
      document.body.dataset.loading = incoming.body.dataset.loading;
      document.body.dataset.konfluxHealth = incoming.body.dataset.konfluxHealth ?? "";
      lastUpdated = new Date().toLocaleTimeString();
      refreshStatus.textContent = `Last updated ${lastUpdated}.`;
      refreshStatus.classList.remove("error-text");
    } catch (error) {
      refreshStatus.textContent = error.message === "Release configuration changed. Reload the page to continue."
        ? error.message : `${lastUpdated ? `Last updated ${lastUpdated}. ` : ""}Cannot refresh release data. Showing the last results; retrying automatically.`;
      refreshStatus.classList.add("error-text");
    } finally {
      dashboardRefreshing = false;
      const { loading, konfluxHealth } = document.body.dataset;
      const regularDelay = konfluxHealth === "unverified" ? 30_000 : 60_000;
      const delay = loading === "true" || konfluxHealth === "pending" ? 1_000 : hasShortRefresh(activeTab) ? 5_000 : regularDelay;
      dashboardTimer = window.setTimeout(refreshDashboard, revision === dashboardRevision ? delay : 0);
    }
  };
  refreshDashboardNow = () => {
    window.clearTimeout(dashboardTimer);
    refreshDashboard();
  };
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) {
      window.clearTimeout(dashboardTimer);
      refreshDashboard();
    }
  });
  refreshDashboard();
});
