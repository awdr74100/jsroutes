import { API } from "./config.js";

export const me = () => fetch(`${API}/me`);
export const rename = (name) => fetch(API + "/me/name", { method: "PATCH", body: name });
export const upload = (file) => fetch(new Request(`${API}/files`, { method: "POST", body: file }));
export const events = () => new EventSource(API + "/events");
export const track = (data) => navigator.sendBeacon(`${API}/analytics`, data);
export const deleteDraft = (id) => {
  const xhr = new XMLHttpRequest();
  xhr.open("DELETE", `${API}/drafts/${id}`);
  xhr.send();
};
