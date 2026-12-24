"use strict";

const $ = id => document.getElementById(id);
const node = (tag, className, text) => {
  const element = document.createElement(tag);
  if (className) element.className = className;
  if (text !== undefined) element.textContent = text;
  return element;
};

const fragment = location.hash.slice(1);
if (/^[a-f0-9]{64}$/.test(fragment)) {
  sessionStorage.setItem("lan-token", fragment);
  history.replaceState(null, "", "/");
}
const token = sessionStorage.getItem("lan-token") || "";
let state = null;
let selected = "";
let notificationPeer = "";
let filter = "all";
let busy = false;
let refreshing = false;
let lastMessages = "";
let lastBanner = "";
let lastList = "";
let toastTimer;
const drafts = new Map();

async function api(path, data, raw = false) {
  const options = {headers: {"X-Lan-Token": token}, credentials: "omit"};
  if (data !== undefined) {
    options.method = "POST";
    if (raw) {
      options.body = data;
    } else {
      options.headers["Content-Type"] = "application/json";
      options.body = JSON.stringify(data);
    }
  }
  const response = await fetch(path, options);
  if (!response.ok) {
    let message = "Request failed (" + response.status + ")";
    try { message = (await response.json()).error || message; } catch (_) {}
    throw new Error(message);
  }
  return response.json();
}

function toast(message, error = false) {
  const element = $("toast");
  element.textContent = message;
  element.classList.toggle("error", error);
  element.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { element.hidden = true; }, 5500);
}

function initials(name) {
  return (name || "PC").split(/[-_. ]+/).filter(Boolean).slice(0, 2)
    .map(word => String.fromCodePoint(word.codePointAt(0)).toUpperCase()).join("") || "PC";
}

function displayName(peer) {
  return peer.nickname || peer.hostname;
}

function currentPeer() {
  return state?.peers?.find(peer => peer.id === selected);
}

function statusText(peer) {
  if (peer.status === "pending") return "Connection request";
  if (peer.status === "blocked") return "Blocked";
  if (peer.remoteStatus === "pending") return "Awaiting their approval";
  if (peer.remoteStatus === "blocked") return "Connection declined";
  if (peer.remoteStatus === "unknown") return "Connection approval required";
  if (peer.status === "trusted") return peer.online ? "Online · Trusted" : "Last known address · Trusted";
  return peer.online ? "Available to connect" : "Offline";
}

function renderList() {
  if (!state) return;
  const term = $("search").value.trim().toLowerCase();
  const signature = JSON.stringify([state.peers, state.favorites, term, filter, selected]);
  if (signature === lastList) return;
  lastList = signature;
  const list = $("device-list");
  list.replaceChildren();
  const peers = state.peers.filter(peer => {
    if (filter === "favorites" && !peer.favorite) return false;
    if (filter === "requests" && peer.status !== "pending") return false;
    return [peer.nickname, peer.hostname, peer.ip].some(value => value?.toLowerCase().includes(term));
  });
  for (const peer of peers) {
    const item = node("button", "device" + (peer.id === selected ? " selected" : ""));
    item.type = "button";
    const name = displayName(peer);
    item.title = name + " · " + statusText(peer);
    item.setAttribute("aria-label", item.title);
    const avatarWrap = node("span", "avatar-wrap");
    avatarWrap.append(node("span", "avatar", initials(name)));
    if (peer.online) avatarWrap.append(node("i", "online-dot"));
    const info = node("span", "device-info");
    info.append(node("strong", "", name));
    const description = peer.status === "pending" || !peer.lastText ? statusText(peer) : peer.lastText;
    info.append(node("small", "", description));
    item.append(avatarWrap, info);
    if (peer.favorite) item.append(node("span", "device-end", "★"));
    item.addEventListener("click", () => selectPeer(peer.id));
    list.append(item);
  }
  if (filter !== "requests") {
    for (const hostname of state.favorites) {
      if (state.peers.some(peer => peer.hostname.toLowerCase() === hostname.toLowerCase()) ||
          !hostname.toLowerCase().includes(term)) continue;
      const item = node("button", "device");
      item.title = "Remove favorite " + hostname;
      const info = node("span", "device-info");
      info.append(node("strong", "", hostname), node("small", "", "Awaiting discovery"));
      item.append(node("span", "avatar", initials(hostname)), info, node("span", "device-end", "★"));
      item.addEventListener("click", async () => {
        if (!confirm("Remove " + hostname + " from favorites?")) return;
        await action("/api/favorite", {hostname, enabled: false});
      });
      list.append(item);
    }
  }
  if (!list.children.length) {
    const text = filter === "requests" ? "No pending connection requests." :
      filter === "favorites" ? "Save a hostname or star a device to add a favorite." :
      term ? "No matching devices." : "Waiting for devices on your LAN. Tap + to find a device by IP address.";
    list.append(node("div", "empty-list", text));
  }
  $("online-count").textContent = state.peers.filter(peer => peer.online).length + " online";
  const count = state.peers.filter(peer => peer.status === "pending").length;
  $("request-count").textContent = count;
  $("request-count").hidden = count === 0;
}

function openConversation(id) {
  notificationPeer = id;
  refresh().catch(error => toast(error.message, true));
}

function mobileBack() {
  const dialog = document.querySelector("dialog[open]");
  if (dialog) dialog.close();
  else if (!$("emoji-picker").hidden) $("emoji-picker").hidden = true;
  else if (selected) selectPeer("");
  else return false;
  return true;
}
$("chat-back").addEventListener("click", mobileBack);

function selectPeer(id) {
  if (selected) drafts.set(selected, $("message-input").value);
  selected = id;
  $("message-input").value = drafts.get(id) || "";
  resizeInput();
  lastMessages = "";
  lastBanner = "";
  $("messages").replaceChildren();
  $("emoji-picker").hidden = true;
  renderList();
  renderChat();
  loadMessages(id).catch(error => toast(error.message, true));
}

function button(text, className, callback) {
  const item = node("button", className, text);
  item.type = "button";
  item.addEventListener("click", callback);
  return item;
}

async function action(path, data, success) {
  try {
    const result = await api(path, data);
    if (success) toast(success);
    await refresh();
    return result;
  } catch (error) {
    toast(error.message, true);
    return null;
  }
}

function renderChat() {
  const peer = currentPeer();
  document.body.classList.toggle("chat-open", !!peer);
  $("welcome").hidden = !!peer;
  $("chat").hidden = !peer;
  if (!peer) return;
  const name = displayName(peer);
  $("chat-avatar").textContent = initials(name);
  $("chat-name").textContent = name;
  $("chat-status").textContent = statusText(peer) + (peer.ip ? " · " + peer.ip : "");
  $("favorite-button").textContent = peer.favorite ? "★" : "☆";
  $("favorite-button").title = peer.favorite ? "Remove favorite" : "Add to favorites";
  const signature = JSON.stringify([peer.id, name, peer.status, peer.remoteStatus, peer.ip]);
  if (signature !== lastBanner) {
    lastBanner = signature;
    const banner = $("trust-banner");
    banner.replaceChildren();
    banner.hidden = false;
    const details = node("div", "trust-text");
    const connect = async () => {
      const result = await action("/api/connect", {id: peer.id, ip: peer.ip || ""});
      if (result) toast(result.remoteStatus === "trusted" ? "Connected" : "Connection request sent");
    };
    const decision = status => action("/api/decision", {id: peer.id, status},
      status === "trusted" ? "Device accepted" : status === "blocked" ? "Device blocked" : "Device unblocked");
    if (peer.status === "pending") {
      details.append(node("strong", "", "Allow " + name + " to connect?"),
        node("small", "", "Accepting allows this device to send messages and files. Your decision is saved."));
      banner.append(details, button("Block", "secondary", () => decision("blocked")),
        button("Accept", "primary", () => decision("trusted")));
    } else if (peer.status === "blocked") {
      details.append(node("strong", "", "Device blocked"), node("small", "", "Incoming messages and files are disabled."));
      banner.append(details, button("Unblock", "secondary", () => decision("pending")));
    } else if (peer.status !== "trusted") {
      details.append(node("strong", "", "Connect to this device"),
        node("small", "", "Request permission to send messages and files and allow this device to reply."));
      banner.append(details, button("Request connection", "primary", connect));
    } else if (["pending", "blocked", "unknown"].includes(peer.remoteStatus)) {
      const pending = peer.remoteStatus === "pending";
      const heading = pending ? "Waiting for approval" :
        peer.remoteStatus === "blocked" ? "Connection declined" : "Connection approval required";
      details.append(node("strong", "", heading),
        node("small", "", "The other device must approve your connection before it can receive messages or files."));
      banner.append(details, button("Refresh request", "secondary", connect));
    } else {
      banner.hidden = true;
    }
  }
  const allowed = peer.status === "trusted" && !["blocked", "pending", "unknown"].includes(peer.remoteStatus) && !busy;
  for (const id of ["message-input", "send-button", "attach-button", "emoji-button", "gif-button"]) {
    $(id).disabled = !allowed;
  }
  $("message-input").placeholder = allowed ? "Write a message…" : "Connection required";
}

function fileSize(bytes) {
  if (bytes < 1024) return bytes + " B";
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + " KB";
  return (bytes / (1024 * 1024)).toFixed(1) + " MB";
}

function mediaURL(message, download = false) {
  return "/api/media?" + new URLSearchParams({
    token, id: message.id, peer: message.peerId, incoming: message.incoming,
    download: download ? "1" : "0"
  });
}

function attachmentBubble(message, bubble) {
  const mime = message.mime || "";
  const supportedImages = ["image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp"];
  if (supportedImages.includes(mime)) {
    const img = node("img", "media-preview");
    img.src = mediaURL(message);
    img.alt = message.filename;
    img.loading = "lazy";
    bubble.append(img);
  } else if (["video/mp4", "video/webm"].includes(mime) ||
             ["audio/mpeg", "audio/wave", "audio/wav", "audio/ogg", "application/ogg"].includes(mime)) {
    const media = node(mime.startsWith("video/") ? "video" : "audio", "media-preview");
    media.controls = true;
    media.preload = "metadata";
    media.src = mediaURL(message);
    bubble.append(media);
  }
  const link = node("a", "file-card");
  link.href = mediaURL(message, true);
  link.download = message.filename;
  if (state.settings.android) {
    link.addEventListener("click", event => {
      event.preventDefault();
      if (event.isTrusted) action("/api/export", {id: message.id, peer: message.peerId, incoming: message.incoming});
    });
  }
  const extension = message.filename.includes(".") ? message.filename.split(".").pop().slice(0, 4).toUpperCase() : "FILE";
  const info = node("span", "file-info");
  info.append(node("strong", "", message.filename), node("small", "", fileSize(message.size || 0)));
  link.append(node("span", "file-icon", extension), info, node("span", "download-icon", "↓"));
  bubble.append(link);
}

function renderMessageText(bubble, text) {
  let offset = 0;
  for (const match of text.matchAll(/(?<![\w@])(?:https?:\/\/|www\.)[^\s<>"'\\]+/gi)) {
    const candidate = match[0];
    let end = candidate.length;
    // Keep sentence punctuation and enclosing brackets outside the link.
    const pairs = {")": "(", "]": "[", "}": "{"};
    const excess = {};
    for (const [close, open] of Object.entries(pairs)) {
      excess[close] = candidate.split(close).length - candidate.split(open).length;
    }
    while (end > 0) {
      const last = candidate[end - 1];
      if (/[.,!?;:…。，！？、”’]/u.test(last)) {
        end--;
      } else if (excess[last] > 0) {
        excess[last]--;
        end--;
      } else {
        break;
      }
    }
    const label = candidate.slice(0, end);
    const address = /^www\./i.test(label) ? "https://" + label : label;
    if (!/^https?:\/\/[^/]/i.test(address)) continue;
    let target;
    try {
      target = new URL(address);
    } catch {
      continue;
    }
    if (target.username || target.password || /[\u0000-\u001f\u007f\u202a-\u202e\u2066-\u2069]/u.test(label)) continue;
    bubble.append(text.slice(offset, match.index));
    const link = button(label, "message-link", async event => {
      if (!event.isTrusted) return;
      try {
        await api("/api/open-link", {url: target.href});
      } catch (error) {
        toast(error.message, true);
      }
    });
    link.setAttribute("role", "link");
    link.title = "Open in default browser\n" + target.href;
    bubble.append(link);
    offset = match.index + end;
  }
  bubble.append(text.slice(offset));
}

async function loadMessages(id) {
  if (!id) return;
  const messages = await api("/api/messages?peer=" + encodeURIComponent(id));
  if (id !== selected) return;
  const signature = JSON.stringify(messages);
  if (signature === lastMessages) return;
  lastMessages = signature;
  const list = $("messages");
  const nearBottom = list.scrollHeight - list.scrollTop - list.clientHeight < 120;
  list.replaceChildren();
  if (!messages.length) {
    list.append(node("div", "message-empty", "Your conversation starts here."));
    return;
  }
  let previousDay = "";
  for (const message of messages) {
    const date = new Date(message.at);
    const day = date.toLocaleDateString(undefined, {weekday: "short", month: "short", day: "numeric", year: "numeric"});
    if (day !== previousDay) {
      list.append(node("div", "day-label", day));
      previousDay = day;
    }
    const row = node("div", "message-row" + (message.incoming ? "" : " outgoing"));
    const bubble = node("div", "message-bubble");
    if (message.filename) attachmentBubble(message, bubble);
    else renderMessageText(bubble, message.text || "");
    const time = date.toLocaleTimeString(undefined, {hour: "2-digit", minute: "2-digit"});
    row.append(bubble, node("span", "message-meta", time + (message.incoming ? "" : " · Delivered")));
    list.append(row);
  }
  if (nearBottom) list.scrollTop = list.scrollHeight;
}

async function refresh() {
  if (refreshing) return;
  refreshing = true;
  try {
    state = await api("/api/state");
    document.body.classList.toggle("android", !!state.settings.android);
    $("chat-back").hidden = !state.settings.android;
    applyTheme(state.settings.theme);
    $("self-name").textContent = state.identity.hostname;
    $("self-avatar").textContent = initials(state.identity.hostname);
    $("self-ip").textContent = state.addresses.join(" · ") || "No private LAN address";
    $("self-ip").title = $("self-ip").textContent;
    $("welcome-firewall").hidden = !state.windows;
    if (notificationPeer && state.peers.some(peer => peer.id === notificationPeer)) {
      document.querySelector("dialog[open]")?.close();
      selectPeer(notificationPeer);
      notificationPeer = "";
    }
    renderList();
    renderChat();
    if (selected) await loadMessages(selected);
  } finally {
    refreshing = false;
  }
}

function resizeInput() {
  const input = $("message-input");
  input.style.height = "38px";
  input.style.height = Math.min(input.scrollHeight, 140) + "px";
}

async function sendMessage(event) {
  event.preventDefault();
  const peer = selected;
  const text = $("message-input").value;
  if (!text.trim() || busy || $("send-button").disabled) return;
  busy = true;
  renderChat();
  try {
    await api("/api/send", {peer, text});
    drafts.delete(peer);
    if (selected === peer) $("message-input").value = "";
    resizeInput();
    await refresh();
  } catch (error) {
    toast(error.message, true);
  } finally {
    busy = false;
    renderChat();
    if (selected === peer) $("message-input").focus();
  }
}

async function uploadFiles(files) {
  if (!files.length || busy || $("attach-button").disabled) return;
  const peer = selected;
  busy = true;
  renderChat();
  const status = $("transfer-status");
  status.hidden = false;
  try {
    for (let index = 0; index < files.length; index++) {
      const file = files[index];
      if (file.size > state.settings.maxFileMB * 1024 * 1024) {
        toast(file.name + " exceeds your file limit", true);
        continue;
      }
      status.textContent = "Sending " + file.name + " (" + (index + 1) + "/" + files.length + ")";
      try {
        await api("/api/upload?" + new URLSearchParams({peer, name: file.name}), file, true);
        await refresh();
      } catch (error) {
        toast(file.name + ": " + error.message, true);
      }
    }
  } finally {
    busy = false;
    status.hidden = true;
    renderChat();
  }
}

const emojis = "😀 😃 😄 😁 😆 😂 🤣 🙂 🙃 😉 😊 😍 😘 😎 🤩 🥳 🤔 😐 😅 😭 😢 😮 😴 😡 🤯 🙌 👏 👍 👎 👌 ✌️ 🤝 🙏 💪 ❤️ 💚 💙 💛 🔥 🎉 🎂 ✅ ❌ 👀 💯 🚀 ☕ 🌟 🐱 🐶".split(" ");
for (const emoji of emojis) {
  $("emoji-picker").append(button(emoji, "", () => {
    const input = $("message-input");
    input.setRangeText(emoji, input.selectionStart, input.selectionEnd, "end");
    input.focus();
    resizeInput();
    $("emoji-picker").hidden = true;
  }));
}

$("emoji-button").addEventListener("click", () => { $("emoji-picker").hidden = !$("emoji-picker").hidden; });
$("attach-button").addEventListener("click", () => $("file-input").click());
$("gif-button").addEventListener("click", () => $("gif-input").click());
for (const id of ["file-input", "gif-input"]) {
  const input = $(id);
  input.addEventListener("change", () => {
    const files = Array.from(input.files || []);
    input.value = "";
    if (files.length) void uploadFiles(files);
  });
  input.addEventListener("cancel", () => {
    input.value = "";
  });
}
$("message-input").addEventListener("input", resizeInput);
$("message-input").addEventListener("keydown", event => {
  if (event.key === "Enter" && !event.shiftKey && !event.isComposing && !state?.settings.android) {
    event.preventDefault();
    $("composer").requestSubmit();
  }
});
$("composer").addEventListener("submit", sendMessage);
let dragDepth = 0;
$("chat").addEventListener("dragenter", event => {
  if (!event.dataTransfer.types.includes("Files")) return;
  event.preventDefault();
  dragDepth++;
  if (!$("attach-button").disabled) $("drop-hint").hidden = false;
});
$("chat").addEventListener("dragover", event => {
  if (event.dataTransfer.types.includes("Files")) event.preventDefault();
});
$("chat").addEventListener("dragleave", event => {
  if (!event.dataTransfer.types.includes("Files")) return;
  dragDepth = Math.max(0, dragDepth - 1);
  if (!dragDepth) $("drop-hint").hidden = true;
});
$("chat").addEventListener("drop", event => {
  event.preventDefault();
  dragDepth = 0;
  $("drop-hint").hidden = true;
  uploadFiles(Array.from(event.dataTransfer.files));
});
// Dropping a URL or file outside the conversation must not navigate the desktop window.
document.addEventListener("dragover", event => event.preventDefault());
document.addEventListener("drop", event => event.preventDefault());
$("search").addEventListener("input", renderList);
for (const item of document.querySelectorAll(".filter")) {
  item.addEventListener("click", () => {
    filter = item.dataset.filter;
    document.querySelectorAll(".filter").forEach(el => el.classList.toggle("active", el === item));
    renderList();
  });
}
$("favorite-button").addEventListener("click", () => {
  const peer = currentPeer();
  if (peer) action("/api/favorite", {hostname: peer.hostname, enabled: !peer.favorite});
});
for (const id of ["add-device", "welcome-add"]) {
  $(id).addEventListener("click", () => $("add-dialog").showModal());
}
$("lookup-form").addEventListener("submit", async event => {
  event.preventDefault();
  const result = await action("/api/lookup", {ip: $("ip-input").value.trim()});
  if (result) {
    $("add-dialog").close();
    $("ip-input").value = "";
    await refresh();
    selectPeer(result.id);
  }
});
$("favorite-form").addEventListener("submit", async event => {
  event.preventDefault();
  const result = await action("/api/favorite", {hostname: $("hostname-input").value.trim(), enabled: true}, "Favorite saved");
  if (result) {
    $("hostname-input").value = "";
    $("add-dialog").close();
  }
});

let storageTree = "";
function setStorageTree(tree) {
  storageTree = tree;
  $("folder-label").textContent = tree ? "Local folder" : "Folder name in Downloads";
  $("download-folder").readOnly = !!tree;
  $("download-folder").value = tree || state.settings.android.folder;
  $("reset-folder").hidden = !tree;
}
$("choose-folder").addEventListener("click", () => action("/api/open-folder", {}));
$("reset-folder").addEventListener("click", () => setStorageTree(""));

function showSettings() {
  if (!state) return;
  const settings = state.settings;
  $("theme").value = settings.theme || "system";
  $("startup").checked = settings.startup;
  $("notifications").checked = settings.notifications;
  $("startup-row").hidden = !state.windows && !settings.android;
  $("background-row").hidden = !settings.android;
  $("desktop-storage").hidden = !!settings.android;
  $("android-storage").hidden = !settings.android;
  if (settings.android) {
    $("startup-label").textContent = "Start after reboot";
    $("startup-description").textContent = "Start receiving once you unlock your phone.";
    $("background").checked = settings.android.background;
    $("startup").disabled = !$("background").checked;
    $("auto-save").checked = settings.android.autoSave;
    setStorageTree(settings.android.tree || "");
    $("download-folder").required = true;
  }
  $("firewall-section").hidden = !state.windows;
  $("retention").value = settings.retentionDays;
  $("max-file").value = settings.maxFileMB;
  $("media-dir").value = settings.mediaDir;
  $("settings-identity").textContent = state.identity.hostname + " · " + state.addresses.join(", ");
  $("settings-fingerprint").textContent = state.identity.id;
  $("settings-dialog").showModal();
  if (state.startupError) toast(state.startupError, true);
}
$("settings-button").addEventListener("click", showSettings);
$("background").addEventListener("change", () => { $("startup").disabled = !$("background").checked; });
$("settings-form").addEventListener("submit", async event => {
  event.preventDefault();
  const retentionDays = Number($("retention").value);
  if (retentionDays > 0 && (state.settings.retentionDays === 0 || retentionDays < state.settings.retentionDays) &&
      !confirm("Message history older than " + retentionDays + " days will be removed. Continue?")) return;
  const result = await action("/api/settings", {
    android: state.settings.android ? {
      background: $("background").checked, autoSave: $("auto-save").checked,
      tree: storageTree, folder: storageTree ? state.settings.android.folder : $("download-folder").value.trim()
    } : undefined,
    startup: $("startup").checked, notifications: $("notifications").checked,
    mediaDir: $("media-dir").value, retentionDays, maxFileMB: Number($("max-file").value),
    theme: $("theme").value
  }, "Settings saved");
  if (result) {
    applyTheme(result.theme);
    $("settings-dialog").close();
  }
});
for (const id of ["firewall-button", "welcome-firewall"]) {
  $(id).addEventListener("click", async () => {
    $(id).disabled = true;
    await action("/api/firewall", {}, "Local subnet firewall exceptions added");
    $(id).disabled = false;
  });
}
$("open-folder").addEventListener("click", () => action("/api/open-folder", {}));
function updateNicknameForm() {
  const name = $("nickname").value.trim();
  const peer = currentPeer();
  $("clear-nickname").hidden = !name;
  $("nickname-error").hidden = true;
  const changed = name !== (peer?.nickname || "");
  $("save-nickname").textContent = changed ? "Save" : "Done";
}

$("details-button").addEventListener("click", () => {
  const peer = currentPeer();
  if (!peer) return;
  $("detail-name").textContent = peer.hostname;
  $("nickname").value = peer.nickname || "";
  updateNicknameForm();
  $("detail-ip").textContent = peer.ip || "Unknown";
  $("detail-id").textContent = peer.id;
  $("block-button").hidden = !peer.status;
  $("block-button").textContent = peer.status === "blocked" ? "Unblock device" : "Block device";
  $("details-dialog").showModal();
});
$("nickname").addEventListener("input", updateNicknameForm);
$("clear-nickname").addEventListener("click", () => {
  $("nickname").value = "";
  updateNicknameForm();
  $("nickname").focus();
});
$("nickname-form").addEventListener("submit", async event => {
  event.preventDefault();
  const id = $("detail-id").textContent;
  const nickname = $("nickname").value.trim();
  const peer = currentPeer();
  const dialog = $("details-dialog");
  if (id !== peer?.id || nickname === (peer.nickname || "")) {
    dialog.close();
    return;
  }
  $("save-nickname").disabled = true;
  try {
    const saved = await api("/api/nickname", {id, nickname});
    if ($("detail-id").textContent === id) dialog.close();
    toast(saved.nickname ? "Nickname saved" : "Nickname removed");
    await refresh();
  } catch (error) {
    if (dialog.open && $("detail-id").textContent === id) {
      $("nickname-error").textContent = error.message;
      $("nickname-error").hidden = false;
    } else toast(error.message, true);
  } finally {
    $("save-nickname").disabled = false;
  }
});
$("block-button").addEventListener("click", async () => {
  const peer = currentPeer();
  if (!peer) return;
  const status = peer.status === "blocked" ? "pending" : "blocked";
  if (await action("/api/decision", {id: peer.id, status}, status === "blocked" ? "Device blocked" : "Device unblocked")) {
    $("details-dialog").close();
  }
});
for (const close of document.querySelectorAll(".close-dialog")) {
  close.addEventListener("click", () => close.closest("dialog").close());
}

refresh().catch(error => {
  $("self-ip").textContent = "Disconnected";
  toast(error.message, true);
});
setInterval(() => {
  if (!document.hidden || !state?.settings.android) refresh().catch(() => { $("self-ip").textContent = "Disconnected"; });
}, 2000);
