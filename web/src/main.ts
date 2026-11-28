import "./styles/tokens.css";
import "./styles/base.css";
import "./styles/app.css";
import "./styles/cosmetics.css";
import { App } from "./ui/app";
import { t } from "./i18n";

document.title = t("app.name");
const root = document.getElementById("app");
if (root) new App(root).start();
