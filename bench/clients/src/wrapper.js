import { API } from "./config.js";

async function request(path, { method = "GET", body } = {}) {
  const res = await fetch(API + path, { method, body: body && JSON.stringify(body) });
  return res.json();
}

export const projects = () => request("/projects");
export const createProject = (p) => request("/projects", { method: "POST", body: p });
export const archive = (id) => request(`/projects/${id}/archive`, { method: "PUT" });
