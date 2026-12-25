"use strict";

// Shared by all pages: the stream list with its players, refreshing and copying links

// ---- Players ----
// A player only runs while its card is on screen and its category is open. Every running player counts
// as a viewer in MediaMTX, so they have to be stopped properly.

const STOP_DELAY = 5000; // how long a card may be off screen before its player stops
const RETRY_MIN = 2000;
const RETRY_MAX = 30000; // every attempt is a new viewer in MediaMTX for about 30 seconds
const MAX_ATTEMPTS = 3; // for streams that never played

const players = new Map(); // card -> running player
const stopTimers = new Map(); // card -> timer that stops the player

// type is "hls" to try a stream that is not ready, see data-connect
function startPlayer(card, type = card.dataset.player) {
    if (players.has(card) || !type || card.dataset.failed) return;

    const box = card.querySelector(".player");
    const player = { type, src: card.dataset.src, hls: null, video: null, retryTimer: 0, retries: 0, played: false };
    players.set(card, player);

    if (type === "webrtc") {
        // MediaMTX's own player page, it reconnects by itself
        const iframe = document.createElement("iframe");
        iframe.src = card.dataset.src;
        iframe.title = "Live video of " + card.dataset.path;
        iframe.allow = "autoplay; fullscreen; picture-in-picture";
        iframe.allowFullscreen = true;
        box.replaceChildren(iframe);
        return;
    }

    const video = document.createElement("video");
    video.controls = true;
    video.muted = true; // browsers only autoplay muted videos
    video.playsInline = true;
    video.setAttribute("aria-label", "Live video of " + card.dataset.path);
    player.video = video;

    const message = document.createElement("div");
    message.className = "player-message";
    box.replaceChildren(video, message);

    if (!card.dataset.player) message.textContent = "Connecting...";
    loadHls(card, player, message);
}

function loadHls(card, player, message) {
    const { video, src } = player;
    const play = () => video.play().catch(() => {}); // autoplay can be blocked, the controls still work
    const giveUp = (reason) => {
        stopPlayer(card);
        card.querySelector(".player-status").textContent = reason; // shown with the play button
    };
    const retry = (reason, code) => {
        // MediaMTX answers 404 when the source works but its HLS muxer does not, otherwise the source is down
        if (!card.dataset.player && code !== 404) {
            giveUp("Could not connect to the stream");
            return;
        }
        if (!player.played && player.retries + 1 >= MAX_ATTEMPTS) {
            card.dataset.failed = "true"; // don't start it again by itself
            giveUp(card.dataset.player && code === 404
                ? "MediaMTX receives this stream, but can't provide it as HLS"
                : "Could not play the stream");
            return;
        }
        const delay = Math.min(RETRY_MIN * 2 ** player.retries++, RETRY_MAX);
        message.textContent = reason + ", retrying...";
        clearTimeout(player.retryTimer);
        player.retryTimer = setTimeout(() => loadHls(card, player, message), delay);
    };
    const playing = () => {
        player.retries = 0;
        player.played = true;
        message.textContent = "";
    };

    if (Hls.isSupported()) {
        const config = { maxLiveSyncPlaybackRate: 1.5 };
        if (!card.dataset.player) {
            // MediaMTX already waits for the source before it answers, so ask only once
            const policy = Hls.DefaultConfig.manifestLoadPolicy.default;
            config.manifestLoadPolicy = { default: { ...policy, errorRetry: null, timeoutRetry: null } };
        }
        const hls = new Hls(config);
        player.hls = hls;
        hls.on(Hls.Events.MANIFEST_PARSED, play);
        hls.on(Hls.Events.FRAG_BUFFERED, playing);
        hls.on(Hls.Events.ERROR, (event, data) => {
            if (!data.fatal) return;
            hls.destroy();
            player.hls = null;

            if (data.details === Hls.ErrorDetails.MANIFEST_INCOMPATIBLE_CODECS_ERROR ||
                data.details === Hls.ErrorDetails.BUFFER_ADD_CODEC_ERROR) {
                message.textContent = "This browser can't play the codecs of this stream";
            } else if (data.response && data.response.code === 404) {
                retry("Stream not found", 404);
            } else if (data.response && data.response.code === 401) {
                retry("Not allowed to read this stream");
            } else {
                retry("Playback failed");
            }
        });
        hls.loadSource(src);
        hls.attachMedia(video);
    } else if (video.canPlayType("application/vnd.apple.mpegurl")) {
        video.onloadedmetadata = play;
        video.onplaying = playing;
        video.onerror = () => retry("Playback failed");
        video.src = src;
    } else {
        message.textContent = "This browser can't play HLS streams";
    }
}

function stopPlayer(card) {
    clearTimeout(stopTimers.get(card));
    stopTimers.delete(card);

    const player = players.get(card);
    if (!player) return;
    players.delete(card);

    clearTimeout(player.retryTimer);
    if (player.hls) player.hls.destroy();
    if (player.video) {
        player.video.onerror = null;
        player.video.removeAttribute("src");
        player.video.load(); // makes the browser drop the connection
    }
    card.querySelector(".player").replaceChildren();
}

// Someone is listening to the stream, or has it open in its own window
function isInUse(card) {
    const video = players.get(card)?.video;
    return !!video && ((!video.muted && !video.paused) || document.pictureInPictureElement === video);
}

function stopWhenUnused(card) {
    clearTimeout(stopTimers.get(card));
    stopTimers.set(card, setTimeout(() => {
        if (isInUse(card)) stopWhenUnused(card);
        else stopPlayer(card);
    }, STOP_DELAY));
}

const onScreen = new Set();
const observer = new IntersectionObserver((entries) => {
    for (const { target: card, isIntersecting } of entries) {
        if (isIntersecting) {
            onScreen.add(card);
            clearTimeout(stopTimers.get(card));
            stopTimers.delete(card);
            startPlayer(card);
        } else {
            onScreen.delete(card);
            if (players.has(card)) stopWhenUnused(card);
        }
    }
}, { rootMargin: "200px" });

// Asking for a stream makes MediaMTX connect to its on-demand source
document.addEventListener("click", (event) => {
    const card = event.target.closest("[data-connect]")?.closest("[data-path]");
    if (!card) return;
    delete card.dataset.failed;
    startPlayer(card, card.dataset.player || "hls");
});

// Closing a category stops its players right away, also when they have sound
document.addEventListener("hide.bs.collapse", (event) => {
    for (const card of event.target.querySelectorAll("[data-path]")) stopPlayer(card);
});

// ---- Stream list ----

const list = document.getElementById("server-paths"); // only on the streams page
const samples = new Map(); // path -> last byte counter, for the bitrate

// Each browser remembers which categories are open, the others start closed
const OPEN_KEY = "openCategories";

function loadOpenCategories() {
    try {
        const names = JSON.parse(localStorage.getItem(OPEN_KEY));
        return Array.isArray(names) ? names : [];
    } catch {
        return []; // storage is blocked or has something else in it
    }
}

// Only saves what is on the page, so categories that are gone are forgotten
function saveOpenCategories() {
    const open = [...list.children].filter((group) => group.querySelector(".collapse.show"));
    try {
        localStorage.setItem(OPEN_KEY, JSON.stringify(open.map((group) => group.dataset.group)));
    } catch {
        // storage is blocked, everything works except remembering
    }
}

function openIfRemembered(group) {
    if (!loadOpenCategories().includes(group.dataset.group)) return;
    group.querySelector(".collapse").classList.add("show");
    const button = group.querySelector(".stream-group-header");
    button.classList.remove("collapsed");
    button.setAttribute("aria-expanded", "true");
}

if (list) {
    list.addEventListener("shown.bs.collapse", saveOpenCategories);
    list.addEventListener("hidden.bs.collapse", saveOpenCategories);
}

// Merges a new list into the page. Only what changed is replaced, so open
// categories stay open and videos keep playing.
function updateList(html) {
    const template = document.createElement("template");
    template.innerHTML = html;

    mergeChildren(list, template.content, "group", (group, next) => {
        mergeChildren(group.querySelector(".row"), next.querySelector(".row"), "path", updateCard);
    });

    for (const card of list.querySelectorAll("[data-path]")) {
        showBitrate(card);
        observer.observe(card); // does nothing for cards it already knows
    }
    document.getElementById("loading-state").hidden = true;
    applyFilter();
}

// Makes the children of parent match those of next, identified by a data attribute
function mergeChildren(parent, next, key, update) {
    const current = new Map([...parent.children].map((child) => [child.dataset[key], child]));
    const incoming = [...next.children];
    const names = new Set(incoming.map((child) => child.dataset[key]));

    for (const [name, child] of current) {
        if (names.has(name)) continue;
        for (const card of child.matches("[data-path]") ? [child] : child.querySelectorAll("[data-path]")) {
            observer.unobserve(card);
            onScreen.delete(card);
            stopPlayer(card);
            samples.delete(card.dataset.path);
        }
        child.remove();
    }

    incoming.forEach((child, index) => {
        const old = current.get(child.dataset[key]);
        if (old) {
            update(old, child);
        } else {
            if (key === "group") openIfRemembered(child);
            parent.insertBefore(child, parent.children[index] || null);
            htmx.process(child);
        }
    });
}

function updateCard(card, next) {
    const playerChanged = card.dataset.player !== next.dataset.player || card.dataset.src !== next.dataset.src;
    const running = players.get(card);
    Object.assign(card.dataset, next.dataset);

    for (const part of next.querySelectorAll("[data-part]")) {
        const old = card.querySelector(`[data-part="${part.dataset.part}"]`);
        const bitrate = part.querySelector(".bitrate");
        if (bitrate) bitrate.textContent = old.querySelector(".bitrate")?.textContent || "";
        if (old.innerHTML !== part.innerHTML) old.replaceChildren(...part.childNodes);
    }

    // A stream that the user started is already playing when it becomes ready
    const keep = running && running.type === card.dataset.player && running.src === card.dataset.src;
    if (playerChanged && !card.dataset.player) {
        delete card.dataset.failed; // it stopped, so the next time may be different
        card.querySelector(".player-status").textContent = "Stream not ready";
    }
    if (playerChanged && !keep) {
        stopPlayer(card);
        if (onScreen.has(card)) startPlayer(card);
    }
}

function showBitrate(card) {
    const now = { bytes: Number(card.dataset.bytes), time: performance.now() };
    const last = samples.get(card.dataset.path);
    if (last && now.time - last.time < 1000) return; // too soon after the last one for a useful number
    samples.set(card.dataset.path, now);

    const output = card.querySelector(".bitrate");
    if (!output || !last || now.bytes < last.bytes) return;
    const kbits = (now.bytes - last.bytes) * 8 / (now.time - last.time);
    output.textContent = kbits >= 1000 ? (kbits / 1000).toFixed(1) + " Mbit/s" : Math.round(kbits) + " kbit/s";
}

// ---- Search and filter ----

function applyFilter() {
    const text = document.getElementById("filter-text").value.trim().toLowerCase();
    const status = document.getElementById("filter-status").value;
    let total = 0;
    let shown = 0;

    for (const group of list.children) {
        const cards = [...group.querySelectorAll("[data-path]")];
        let matching = 0;
        for (const card of cards) {
            const names = card.dataset.path + "\n" + group.dataset.group + "\n" + card.querySelector(".stream-name").textContent;
            card.hidden = !((!status || card.dataset.status === status) && names.toLowerCase().includes(text));
            if (!card.hidden) matching++;
        }
        group.hidden = matching === 0;
        group.querySelector(".group-count").textContent = matching === cards.length ? matching : `${matching} of ${cards.length}`;
        total += cards.length;
        shown += matching;
    }

    document.getElementById("stream-count").textContent = shown === total ? `${total} Streams` : `${shown} of ${total} Streams`;
    const empty = document.getElementById("empty-state");
    empty.hidden = shown > 0 || !lastUpdate;
    empty.textContent = total ? "No streams match the filter." : "There are no active streams on the MediaMTX server.";
}

if (list) {
    document.getElementById("filter-text").addEventListener("input", applyFilter);
    document.getElementById("filter-status").addEventListener("change", applyFilter);
}

// ---- Refreshing ----

const contentIds = ["server-paths", "recording-paths", "monitoring-content"]; // the main content of each page
const errorBox = document.getElementById("connection-error");
let lastUpdate = null;

htmx.config.timeout = 15000;

// Used in the hx-trigger attributes: no polling in the background or when Auto is switched off
function shouldPoll() {
    return !document.hidden && document.getElementById("autoRefreshToggle")?.checked !== false;
}

// Closes the sections in the new HTML that the user closed on the page. This has to be done
// before the swap, because htmx sets the attributes of elements with an id again afterwards.
function keepCollapsed(target, html) {
    const template = document.createElement("template");
    template.innerHTML = html;
    for (const closed of target.querySelectorAll(".collapse:not(.show)")) {
        const section = template.content.getElementById(closed.id);
        if (!section) continue;
        section.classList.remove("show");
        const button = template.content.querySelector(`[aria-controls="${CSS.escape(closed.id)}"]`);
        button.classList.add("collapsed");
        button.setAttribute("aria-expanded", "false");
    }
    return template.innerHTML;
}

document.addEventListener("htmx:beforeSwap", (event) => {
    const { target, xhr } = event.detail;
    if (!contentIds.includes(target.id) || xhr.status !== 200) return;

    lastUpdate = new Date();
    errorBox.hidden = true;
    if (target === list) {
        event.detail.shouldSwap = false; // we merge it ourselves
        updateList(xhr.responseText);
    } else if (target.hasAttribute("data-keep-collapsed")) {
        event.detail.serverResponse = keepCollapsed(target, xhr.responseText);
    }
});

let modalRequest = null; // the element that loads the content of the open modal

// Open the modal right away, the details of a recording can take a while
document.addEventListener("htmx:beforeRequest", (event) => {
    const { target, elt } = event.detail;
    if (!target.classList.contains("modal-body")) return;
    modalRequest = elt;
    const spinner = document.createElement("div");
    spinner.className = "loading-state";
    spinner.innerHTML = '<div class="spinner-border text-secondary mb-3" role="status"></div><p>Loading, this can take a while for long recordings...</p>';
    if (document.getElementById("streamDetailContent") === target) spinner.lastChild.textContent = "Loading...";
    target.replaceChildren(spinner);
    target.closest(".modal").querySelector(".modal-title").textContent = "Loading...";
    bootstrap.Modal.getOrCreateInstance(target.closest(".modal")).show();
});

document.addEventListener("htmx:afterSwap", (event) => {
    const { target } = event.detail;

    // The details were loaded into the modal
    if (target.classList.contains("modal-body")) {
        const card = target.querySelector("[data-player]");
        if (card) startPlayer(card);
    }
});

document.addEventListener("hidden.bs.modal", (event) => {
    if (modalRequest) htmx.trigger(modalRequest, "htmx:abort"); // does nothing when it is done
    modalRequest = null;
    const content = event.target.querySelector(".modal-body");
    const card = content.querySelector("[data-player]");
    if (card) stopPlayer(card);
    const video = content.querySelector("video");
    if (video) {
        video.removeAttribute("src");
        video.load(); // makes the browser drop the connection
    }
    content.replaceChildren();
});

function showError(event, reason) {
    if (!contentIds.includes(event.detail.target?.id)) {
        // Polling something small, like the viewer count, is retried anyway
        if (event.detail.target?.classList.contains("modal-body")) event.detail.target.textContent = reason;
        return;
    }
    errorBox.textContent = reason + (lastUpdate ? ` Showing the data from ${lastUpdate.toLocaleTimeString()}.` : "");
    errorBox.hidden = false;
}

document.addEventListener("htmx:responseError", (event) => showError(event, event.detail.xhr.status === 404
    ? "This is no longer available on the MediaMTX server."
    : "Can't get the data from MediaMTX."));
document.addEventListener("htmx:sendError", (event) => showError(event, "Can't reach the path viewer."));
document.addEventListener("htmx:timeout", (event) => showError(event, "The path viewer is not responding."));

// ---- Copy links and play recordings ----

function showToast(text, color = "success") {
    const element = document.createElement("div");
    element.className = `toast text-bg-${color} border-0`;
    element.setAttribute("role", "status");
    const body = document.createElement("div");
    body.className = "toast-body text-break";
    body.textContent = text;
    element.append(body);
    document.getElementById("toastContainer").append(element);
    element.addEventListener("hidden.bs.toast", () => element.remove());
    new bootstrap.Toast(element, { delay: 3000 }).show();
}

async function copyText(text, button) {
    if (window.isSecureContext && navigator.clipboard) {
        await navigator.clipboard.writeText(text);
        return;
    }

    // Without HTTPS the clipboard API is not available. The text area has to be
    // next to the button, because an open modal keeps the focus inside.
    const textArea = document.createElement("textarea");
    textArea.value = text;
    textArea.style.position = "fixed";
    button.after(textArea);
    textArea.select();
    const copied = document.execCommand("copy");
    textArea.remove();
    button.focus();
    if (!copied) throw new Error("copy failed");
}

document.addEventListener("click", async (event) => {
    const copy = event.target.closest("[data-copy]");
    if (copy) {
        const link = copy.dataset.copy;
        try {
            await copyText(link, copy);
            showToast("Copied " + link);
        } catch {
            showToast("Could not copy, the link is " + link, "danger");
        }
    }

    const play = event.target.closest("[data-play]");
    if (play) {
        const video = document.getElementById("recordingVideo");
        const container = document.getElementById("recordingPlayer");
        container.classList.remove("d-none");
        video.src = play.dataset.play;
        video.play().catch(() => {}); // the player shows the problem
        container.scrollIntoView({ behavior: "smooth" });
    }
});
