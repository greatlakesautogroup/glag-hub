import { StrictMode, useEffect, useLayoutEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import { ConfigProvider, theme } from "antd";
import { Hub } from "./Hub.tsx";
import "./styles/style.css";
import "./styles/workspace.css";
import "./styles/forms.css";
import "./styles/users.css";
import "./styles/details.css";

const appearanceKey = "glag-appearance";
const preference = window.matchMedia("(prefers-color-scheme: dark)");
const white = "#ffffff";
const navy = "#1a2660";
const palettes = {
  light: {
    algorithm: theme.defaultAlgorithm,
    background: white,
    colorPrimary: navy,
    colorBgContainer: white,
    segmented: { trackBg: "#f3f5f9", itemSelectedBg: white, itemSelectedColor: navy },
  },
  dark: {
    algorithm: theme.darkAlgorithm,
    background: "#101522",
    colorPrimary: "#a9bdff",
    colorBgContainer: "#191f30",
    segmented: { trackBg: "#1b2335", itemSelectedBg: "#354262", itemSelectedColor: white },
  },
};

export type Appearance = "system" | keyof typeof palettes;

function systemScheme(): keyof typeof palettes {
  return preference.matches ? "dark" : "light";
}

function initialMode(): Appearance {
  try {
    const saved = localStorage.getItem(appearanceKey);
    if (saved === "light" || saved === "dark") return saved;
  } catch {}
  return "system";
}

function App() {
  const [mode, setMode] = useState<Appearance>(initialMode);
  const [system, setSystem] = useState(systemScheme);
  const scheme = mode === "system" ? system : mode;
  const palette = palettes[scheme];

  useEffect(() => {
    const change = () => setSystem(systemScheme());
    preference.addEventListener("change", change);
    return () => preference.removeEventListener("change", change);
  }, []);

  useEffect(() => {
    try { localStorage.setItem(appearanceKey, mode); } catch {}
  }, [mode]);

  useLayoutEffect(() => {
    document.documentElement.dataset.theme = scheme;
    document.querySelector('meta[name="theme-color"]')?.setAttribute("content", palette.background);
  }, [scheme, palette]);

  return (
    <ConfigProvider theme={{
      algorithm: palette.algorithm,
      token: {
        fontFamily: "Roboto, Arial, sans-serif",
        colorPrimary: palette.colorPrimary,
        colorBgContainer: palette.colorBgContainer,
        borderRadius: 6,
        borderRadiusLG: 8,
        controlHeightLG: 44,
      },
      components: { Segmented: palette.segmented },
    }}>
      <Hub mode={mode} setMode={setMode} />
    </ConfigProvider>
  );
}

createRoot(document.getElementById("root")!).render(<StrictMode><App /></StrictMode>);
