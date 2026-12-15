import $ from "jquery";
import { API } from "./config.js";

export const prefs = () => $.getJSON(API + "/prefs");
export const savePrefs = (p) => $.ajax({ url: `${API}/prefs`, type: "PUT", data: p });
export const signIn = (c) => $.post(API + "/auth/login", c);
export const signOut = () => $.ajax(API + "/auth/logout", { method: "POST" });
