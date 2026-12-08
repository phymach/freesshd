// freeSSHd web administration front-end. Plain JavaScript, no build step.
// Every request carries the X-FreeSSHd-CSRF header; the browser supplies
// the HTTP Basic credentials.
"use strict";

const CSRF = { "X-FreeSSHd-CSRF": "1" };

async function api(method, path, body) {
  const opts = { method, headers: Object.assign({}, CSRF), credentials: "same-origin" };
  if (body !== undefined) {
    opts.headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body);
  }
  const res = await fetch(path, opts);
  const text = await res.text();
  let data = null;
  if (text) {
    try { data = JSON.parse(text); } catch (e) { data = text; }
  }
  if (!res.ok) {
    const msg = data && data.error ? data.error + (data.field ? " (" + data.field + ")" : "") : res.status + " " + res.statusText;
    throw new Error(msg);
  }
  return data;
}

function el(tag, attrs, ...children) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (k === "onclick" || k === "onchange") e[k] = v;
    else if (k === "checked") e.checked = !!v;
    else if (k === "value") e.value = v;
    else e.setAttribute(k, v);
  }
  for (const c of children) {
    if (c === null || c === undefined) continue;
    e.append(c instanceof Node ? c : document.createTextNode(String(c)));
  }
  return e;
}

function say(text, isError) {
  const m = document.getElementById("msg");
  m.textContent = text;
  m.className = isError ? "error" : "";
}

async function guarded(fn) {
  try { await fn(); } catch (e) { say(e.message, true); }
}

const content = () => document.getElementById("content");

// ---- config form helpers ----

let cfg = null;

async function loadConfig() { cfg = await api("GET", "/api/config"); }

function field(label, section, key, type, options) {
  const cur = cfg[section][key];
  let input;
  if (type === "select") {
    input = el("select", {});
    for (const [v, t] of options) input.append(el("option", { value: v }, t));
    input.value = String(cur);
    input.onchange = () => { cfg[section][key] = Number(input.value); };
  } else if (type === "check") {
    input = el("input", { type: "checkbox", checked: cur === 1 });
    input.onchange = () => { cfg[section][key] = input.checked ? 1 : 0; };
  } else if (type === "number") {
    input = el("input", { type: "number", value: cur });
    input.onchange = () => { cfg[section][key] = Number(input.value); };
  } else {
    input = el("input", { type: "text", value: cur });
    input.onchange = () => { cfg[section][key] = input.value; };
  }
  return el("label", {}, el("span", {}, label), input);
}

async function saveConfig() {
  const r = await api("PUT", "/api/config", cfg);
  say(r && r.restartRequired ? "Saved. Restart the server for the listen address/port to take effect." : "Saved and applied.");
  await loadConfig();
}

function configPage(title, fields) {
  return async () => {
    await loadConfig();
    const c = content();
    c.replaceChildren(el("h2", {}, title), ...fields(),
      el("button", { class: "primary", onclick: () => guarded(saveConfig) }, "Apply"));
  };
}

const authOpts = [["0", "Allowed"], ["1", "Disabled"], ["2", "Required"]];

// ---- pages ----

const pages = {
  status: async () => {
    const st = await api("GET", "/api/status");
    const row = (name, key, s) => el("tr", {},
      el("td", {}, name),
      el("td", { class: s.running ? "running" : "stopped" }, s.running ? "running" : "stopped"),
      el("td", {}, s.addr || ""),
      el("td", {}, s.sessions),
      el("td", {},
        el("button", { onclick: () => guarded(async () => { await api("POST", "/api/servers/" + key + "/start"); show("status"); }) }, "Start"), " ",
        el("button", { onclick: () => guarded(async () => { await api("POST", "/api/servers/" + key + "/stop"); show("status"); }) }, "Stop")));
    content().replaceChildren(el("h2", {}, "Server status"),
      el("table", {}, el("tr", {}, el("th", {}, "Server"), el("th", {}, "State"), el("th", {}, "Address"), el("th", {}, "Online users"), el("th", {}, "")),
        row("SSH server", "ssh", st.ssh), row("Telnet server", "telnet", st.telnet)));
  },
  telnet: configPage("Telnet", () => [
    field("Listen address", "Telnet", "ListenAddress"),
    field("Port", "Telnet", "ListenPort", "number"),
    field("Max connections (0 = unlimited)", "Telnet", "MaxConnections", "number"),
    field("Idle timeout (seconds)", "Telnet", "Timeout", "number"),
    field("Banner (text or file)", "Telnet", "Banner"),
    field("Command shell", "Telnet", "CMD"),
    field("Start telnet server with service", "Telnet", "Run", "check"),
  ]),
  ssh: configPage("SSH", () => [
    field("Listen address", "SSH", "ListenAddress"),
    field("Port", "SSH", "ListenPort", "number"),
    field("Max connections (0 = unlimited)", "SSH", "MaxConnections", "number"),
    field("Idle timeout (seconds)", "SSH", "Timeout", "number"),
    field("Banner (text or file)", "SSH", "Banner"),
    field("Command shell", "SSH", "CMD"),
    field("Start SSH server with service", "SSH", "Run", "check"),
  ]),
  authentication: configPage("Authentication", () => [
    field("Password authentication", "SSH", "PasswordAuth", "select", authOpts),
    field("Public key authentication", "SSH", "PublickeyAuth", "select", authOpts),
    field("Public key folder", "SSH", "PublickeyPath"),
  ]),
  encryption: configPage("Encryption", () => [
    field("Cipher", "SSH", "Ciphers", "select", [["0", "Any"], ["2", "3DES"], ["3", "AES (all)"], ["5", "AES128"], ["6", "AES192"], ["7", "AES256"],
      ["1", "DES (unsupported, uses any)"], ["4", "Blowfish (unsupported, uses any)"], ["8", "CAST128 (unsupported, uses any)"]]),
  ]),
  tunneling: configPage("Tunneling", () => [
    field("Allow local port forwarding", "Tunnel", "LocalTunnel", "check"),
    field("Local forwarding to localhost only", "Tunnel", "LocalTunnelOnly", "check"),
    field("Allow remote port forwarding", "Tunnel", "RemoteTunnel", "check"),
    field("Remote forwarding on localhost only", "Tunnel", "RemoteTunnelOnly", "check"),
  ]),
  sftp: configPage("SFTP", () => [field("SFTP home path", "SFTP", "HomePath")]),
  hostrestrictions: async () => {
    await loadConfig();
    const ta = el("textarea", {});
    ta.value = (cfg.Access.HostRestrictions || []).join("\n");
    const mode = el("select", {}, el("option", { value: "0" }, "Refuse these hosts"), el("option", { value: "1" }, "Allow only these hosts"));
    mode.value = String(cfg.Access.HostRestrictionsAllow);
    content().replaceChildren(el("h2", {}, "Host restrictions"),
      el("p", {}, "One wildmat pattern per line (* and ?, case sensitive)."),
      el("label", {}, el("span", {}, "Mode"), mode), ta, el("br"),
      el("button", { class: "primary", onclick: () => guarded(async () => {
        cfg.Access.HostRestrictions = ta.value.split(/\r?\n/).map(s => s.trim()).filter(s => s);
        cfg.Access.HostRestrictionsAllow = Number(mode.value);
        await saveConfig();
      }) }, "Apply"));
  },
  logging: configPage("Logging", () => [
    field("Log events", "Logging", "LogEvents", "check"),
    field("Log file", "Logging", "LogFilePath"),
    field("Resolve IP addresses", "Logging", "LogResolveIP", "check"),
  ]),
  users: async () => {
    const users = await api("GET", "/api/users");
    const authName = ["NT authentication", "Password (SHA1)", "Public key only"];
    const table = el("table", {}, el("tr", {}, ...["Name", "Authorization", "Domain", "Shell", "SFTP", "Tunnel", "Password set", ""].map(h => el("th", {}, h))));
    for (const u of users) {
      table.append(el("tr", {}, el("td", {}, u.Name), el("td", {}, authName[u.Auth] || u.Auth), el("td", {}, u.Domain),
        el("td", {}, u.Shell ? "yes" : "no"), el("td", {}, u.SFTP ? "yes" : "no"), el("td", {}, u.Tunnel ? "yes" : "no"),
        el("td", {}, u.PasswordSet ? "yes" : "no"),
        el("td", {}, el("button", { onclick: () => userForm(u) }, "Change"), " ",
          el("button", { onclick: () => guarded(async () => {
            if (!confirm("Delete user " + u.Name + "?")) return;
            await api("DELETE", "/api/users/" + encodeURIComponent(u.Name));
            say("User deleted."); show("users");
          }) }, "Remove"))));
    }
    content().replaceChildren(el("h2", {}, "Users"), table, el("button", { onclick: () => userForm(null) }, "Add"));
  },
  online: async () => {
    const list = await api("GET", "/api/sessions");
    const table = el("table", {}, el("tr", {}, ...["ID", "Protocol", "User", "Remote address", "Since", "Services", ""].map(h => el("th", {}, h))));
    for (const s of list) {
      table.append(el("tr", {}, el("td", {}, s.ID), el("td", {}, s.Protocol), el("td", {}, s.User), el("td", {}, s.RemoteAddr),
        el("td", {}, new Date(s.Since).toLocaleString()), el("td", {}, (s.Services || []).join(", ")),
        el("td", {}, el("button", { onclick: () => guarded(async () => {
          await api("DELETE", "/api/sessions/" + s.ID); say("Disconnected."); show("online");
        }) }, "Disconnect"))));
    }
    content().replaceChildren(el("h2", {}, "Online users"), table, el("button", { onclick: () => show("online") }, "Refresh"));
  },
  hostkeys: async () => {
    const keys = await api("GET", "/api/hostkeys");
    const table = el("table", {}, el("tr", {}, ...["Path", "Type", "Bits", "SHA256 fingerprint", "MD5 fingerprint"].map(h => el("th", {}, h))));
    for (const k of keys) {
      table.append(el("tr", {}, el("td", {}, k.Path), el("td", {}, k.Type), el("td", {}, k.Bits), el("td", {}, k.SHA256), el("td", {}, k.MD5)));
    }
    const slot = el("select", {}, el("option", { value: "rsa" }, "RSA key slot (RSAKeyPath)"), el("option", { value: "dsa" }, "Second key slot (DSAKeyPath)"));
    const kind = el("select", {}, el("option", { value: "rsa" }, "RSA"), el("option", { value: "ed25519" }, "Ed25519"), el("option", { value: "ecdsa" }, "ECDSA"));
    const bits = el("input", { type: "number", value: 0 });
    content().replaceChildren(el("h2", {}, "Host keys"), table,
      el("h3", {}, "Generate new key"),
      el("label", {}, el("span", {}, "Slot"), slot),
      el("label", {}, el("span", {}, "Type"), kind),
      el("label", {}, el("span", {}, "Bits (0 = default)"), bits),
      el("button", { class: "primary", onclick: () => guarded(async () => {
        await api("POST", "/api/hostkeys", { slot: slot.value, kind: kind.value, bits: Number(bits.value) });
        say("Key generated. Restart the SSH server to use it."); show("hostkeys");
      }) }, "Generate"));
  },
};

function userForm(u) {
  const isNew = !u;
  u = u || { Name: "", Auth: 1, Domain: "", Shell: true, SFTP: true, Tunnel: false };
  const name = el("input", { type: "text", value: u.Name });
  const auth = el("select", {}, el("option", { value: "0" }, "NT authentication"), el("option", { value: "1" }, "Password stored as SHA1 hash"), el("option", { value: "2" }, "Public key (SSH only)"));
  auth.value = String(u.Auth);
  const domain = el("input", { type: "text", value: u.Domain });
  const pw = el("input", { type: "password", value: "" });
  const pw2 = el("input", { type: "password", value: "" });
  const shell = el("input", { type: "checkbox", checked: u.Shell });
  const sftp = el("input", { type: "checkbox", checked: u.SFTP });
  const tunnel = el("input", { type: "checkbox", checked: u.Tunnel });
  content().replaceChildren(el("h2", {}, isNew ? "Add user" : "Change user " + u.Name),
    el("label", {}, el("span", {}, "Login"), name),
    el("label", {}, el("span", {}, "Authorization"), auth),
    el("label", {}, el("span", {}, "Domain (NT authentication)"), domain),
    el("label", {}, el("span", {}, isNew ? "Password" : "New password (empty = keep)"), pw),
    el("label", {}, el("span", {}, "Password (repeat)"), pw2),
    el("label", {}, el("span", {}, "Shell"), shell),
    el("label", {}, el("span", {}, "SFTP"), sftp),
    el("label", {}, el("span", {}, "Tunneling"), tunnel),
    el("button", { class: "primary", onclick: () => guarded(async () => {
      if (pw.value !== pw2.value) throw new Error("Passwords do not match.");
      const body = { Name: name.value, Auth: Number(auth.value), Domain: domain.value, Shell: shell.checked, SFTP: sftp.checked, Tunnel: tunnel.checked };
      if (pw.value) body.password = pw.value;
      if (isNew) await api("POST", "/api/users", body);
      else await api("PUT", "/api/users/" + encodeURIComponent(u.Name), body);
      say("User saved."); show("users");
    }) }, "OK"), " ",
    el("button", { onclick: () => show("users") }, "Cancel"));
}

function show(tab) {
  for (const b of document.querySelectorAll("#tabs button")) b.classList.toggle("active", b.dataset.tab === tab);
  guarded(pages[tab]);
}

document.addEventListener("DOMContentLoaded", () => {
  for (const b of document.querySelectorAll("#tabs button")) b.onclick = () => { say(""); show(b.dataset.tab); };
  show("status");
});
