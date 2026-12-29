import { GlobalOutlined } from "@ant-design/icons";
import { Dropdown } from "antd";
import { useTranslation } from "react-i18next";

const options: { key: string; label: string }[] = [
  { key: "zh", label: "中文" },
  { key: "en", label: "English" },
];

export default function LanguageSwitcher() {
  const { i18n } = useTranslation();
  const current = i18n.resolvedLanguage === "en" ? "en" : "zh";

  return (
    <Dropdown
      menu={{
        selectable: true,
        selectedKeys: [current],
        items: options,
        onClick: ({ key }) => i18n.changeLanguage(key),
      }}
    >
      <button
        type="button"
        className="inline-flex items-center gap-1 rounded-full px-3 py-1 text-sm font-medium text-sky-muted hover:text-sky-primary-hover cursor-pointer border-0 bg-transparent"
      >
        <GlobalOutlined />
        {options.find((o) => o.key === current)?.label}
      </button>
    </Dropdown>
  );
}
