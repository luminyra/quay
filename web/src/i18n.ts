import i18n from "i18next";
import LanguageDetector from "i18next-browser-languagedetector";
import { initReactI18next } from "react-i18next";
import { z } from "zod";
import zodEn from "zod/v4/locales/en.js";
import zodZh from "zod/v4/locales/zh-CN.js";

import en from "@/locales/en.json";
import zh from "@/locales/zh.json";

export const languages = { en: "English", zh: "中文" } as const;
export type Language = keyof typeof languages;

// The language follows the browser's until one is picked from the user
// menu; the pick is kept in localStorage. Validation messages from zod
// follow it too.
i18n.on("languageChanged", (lng) => {
  document.documentElement.lang = lng === "zh" ? "zh-CN" : "en";
  z.config(lng === "zh" ? zodZh() : zodEn());
});

void i18n
  .use(LanguageDetector)
  .use(initReactI18next)
  .init({
    resources: { en: { translation: en }, zh: { translation: zh } },
    supportedLngs: Object.keys(languages),
    nonExplicitSupportedLngs: true,
    load: "languageOnly",
    fallbackLng: "en",
    interpolation: { escapeValue: false },
    detection: { order: ["localStorage", "navigator"], lookupLocalStorage: "quay.lang", caches: ["localStorage"] },
  });

export default i18n;
