import { API } from "./config.js";

export const audit = (id) => fetch(`${API}/admin/audit/${id}`, { method: "DELETE" });
