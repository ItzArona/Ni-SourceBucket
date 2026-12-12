import { useEffect, useState } from "react";
import { Box, Database, Layers, Palette, Sparkles } from "lucide-react";
import "../features.css";
import { safeImageSource } from "../profile";

export function ProjectTypeIcon({
  type,
  size = 22,
  strokeWidth = 1.4,
}: {
  type: string;
  size?: number;
  strokeWidth?: number;
}) {
  switch (type) {
    case "modpack":
      return <Layers size={size} strokeWidth={strokeWidth} />;
    case "resourcepack":
      return <Palette size={size} strokeWidth={strokeWidth} />;
    case "shader":
      return <Sparkles size={size} strokeWidth={strokeWidth} />;
    case "datapack":
      return <Database size={size} strokeWidth={strokeWidth} />;
    default:
      return <Box size={size} strokeWidth={strokeWidth} />;
  }
}

export function ProjectIcon({
  icon,
  type,
  name,
  size = 23,
  strokeWidth = 1.35,
  className = "",
}: {
  icon?: string | null;
  type: string;
  name?: string;
  size?: number;
  strokeWidth?: number;
  className?: string;
}) {
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    setFailed(false);
  }, [icon]);

  const image = safeImageSource(icon);
  const showImage = Boolean(image && !failed);

  return (
    <span
      className={`project-glyph ${type} ${
        showImage ? "has-icon" : ""
      } ${className}`.trim()}
    >
      {showImage ? (
        <img
          src={image}
          alt={name ? `${name} 图标` : "项目图标"}
          className="project-glyph-img"
          loading="lazy"
          draggable={false}
          onError={() => setFailed(true)}
        />
      ) : (
        <ProjectTypeIcon type={type} size={size} strokeWidth={strokeWidth} />
      )}
    </span>
  );
}
