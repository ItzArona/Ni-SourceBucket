import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
  type PointerEvent as ReactPointerEvent,
  type WheelEvent as ReactWheelEvent,
} from "react";
import { createPortal } from "react-dom";
import {
  Check,
  LoaderCircle,
  RotateCcw,
  X,
  ZoomIn,
  ZoomOut,
} from "lucide-react";
import { ErrorBox } from "../ui";
import "../features.css";

export interface CropResult {
  file: File;
  blob: Blob;
  dataUrl: string;
}

export interface ImageCropperModalProps {
  /** File or image URL/dataURL to crop. Modal renders when truthy. */
  source: File | string | null;
  /** Modal heading text */
  title?: string;
  /** Helper subtitle */
  subtitle?: string;
  /** Mask preview shape: circle for avatars, rounded for project icons */
  shape?: "circle" | "rounded";
  /** Exported square image size in px (default 512) */
  outputSize?: number;
  /** Preferred output MIME type (default image/png) */
  outputType?: "image/png" | "image/webp";
  /** Output file name (default cropped.png) */
  fileName?: string;
  /** Confirm button label */
  confirmLabel?: string;
  /** External busy state (e.g. while uploading after confirm) */
  busy?: boolean;
  onCancel: () => void;
  onConfirm: (result: CropResult) => void | Promise<void>;
}

const MIN_ZOOM = 1;
const MAX_ZOOM = 4;
const ZOOM_STEP = 0.15;
const CROP_SIZE_DESKTOP = 248;
const CROP_SIZE_MOBILE = 216;

function clamp(value: number, min: number, max: number) {
  return Math.min(Math.max(value, min), max);
}

function getCropSize() {
  if (typeof window !== "undefined" && window.innerWidth <= 600) {
    return CROP_SIZE_MOBILE;
  }
  return CROP_SIZE_DESKTOP;
}

export function ImageCropperModal({
  source,
  title = "裁剪图片",
  subtitle = "拖动调整位置，滚轮或滑块缩放画面",
  shape = "rounded",
  outputSize = 512,
  outputType = "image/png",
  fileName,
  confirmLabel = "确认裁剪",
  busy = false,
  onCancel,
  onConfirm,
}: ImageCropperModalProps) {
  const [imageUrl, setImageUrl] = useState<string | null>(null);
  const [naturalSize, setNaturalSize] = useState<{
    w: number;
    h: number;
  } | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [cropSize, setCropSize] = useState<number>(() => getCropSize());

  const [zoom, setZoom] = useState(1);
  const [offset, setOffset] = useState<{ x: number; y: number }>({
    x: 0,
    y: 0,
  });
  const [dragging, setDragging] = useState(false);
  const [exporting, setExporting] = useState(false);

  const dialogRef = useRef<HTMLDialogElement | null>(null);
  const imgRef = useRef<HTMLImageElement | null>(null);
  const dragRef = useRef<{
    pointerId: number;
    startX: number;
    startY: number;
    originX: number;
    originY: number;
  } | null>(null);
  const sliderTrackRef = useRef<HTMLDivElement | null>(null);
  const sliderDragRef = useRef<number | null>(null);

  // Manage object URL lifecycle when source is a File
  useEffect(() => {
    setNaturalSize(null);
    setLoadError(null);
    setZoom(1);
    setOffset({ x: 0, y: 0 });

    if (!source) {
      setImageUrl(null);
      return;
    }
    if (typeof source === "string") {
      if (!/^data:image\/(?:png|jpeg|webp);base64,/.test(source)) {
        setImageUrl(null);
        setLoadError("仅支持内嵌 PNG、JPEG 或 WebP 图片。");
        return;
      }
      setImageUrl(source);
      return;
    }
    if (source.size > 10 * 1024 * 1024) {
      setImageUrl(null);
      setLoadError("原图超过 10 MiB，请先缩小图片。");
      return;
    }
    const url = URL.createObjectURL(source);
    setImageUrl(url);
    return () => {
      URL.revokeObjectURL(url);
    };
  }, [source]);

  // Responsive crop frame size
  useEffect(() => {
    const onResize = () => setCropSize(getCropSize());
    window.addEventListener("resize", onResize);
    return () => window.removeEventListener("resize", onResize);
  }, []);

  // Keep keyboard focus inside the cropper, including above a parent editor.
  useEffect(() => {
    if (!source) return;
    const dialog = dialogRef.current;
    if (!dialog) return;
    const previous = document.activeElement as HTMLElement | null;
    const trapFocus = (event: KeyboardEvent) => {
      if (event.key !== "Tab") return;
      const controls = Array.from(
        dialog.querySelectorAll<HTMLElement>(
          'button:not(:disabled), [href], input:not(:disabled):not([type="hidden"]), [tabindex]:not([tabindex="-1"])'
        )
      ).filter((control) => control.getClientRects().length > 0);
      const first = controls[0];
      const last = controls[controls.length - 1];
      if (!first) {
        event.preventDefault();
        dialog.focus();
        return;
      }
      if (
        event.shiftKey &&
        (document.activeElement === first || document.activeElement === dialog)
      ) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault();
        first.focus();
      }
    };
    dialog.showModal();
    dialog.addEventListener("keydown", trapFocus);
    return () => {
      dialog.removeEventListener("keydown", trapFocus);
      dialog.close();
      previous?.focus();
    };
  }, [source]);

  const baseScale = naturalSize
    ? Math.max(cropSize / naturalSize.w, cropSize / naturalSize.h)
    : 1;

  const clampOffset = useCallback(
    (x: number, y: number, targetZoom: number) => {
      if (!naturalSize) return { x: 0, y: 0 };
      const dispW = naturalSize.w * baseScale * targetZoom;
      const dispH = naturalSize.h * baseScale * targetZoom;
      const maxX = Math.max(0, (dispW - cropSize) / 2);
      const maxY = Math.max(0, (dispH - cropSize) / 2);
      return {
        x: clamp(x, -maxX, maxX),
        y: clamp(y, -maxY, maxY),
      };
    },
    [naturalSize, baseScale, cropSize]
  );

  const applyZoom = useCallback(
    (nextZoomRaw: number) => {
      const nextZoom = clamp(
        Math.round(nextZoomRaw * 100) / 100,
        MIN_ZOOM,
        MAX_ZOOM
      );
      setZoom((prevZoom) => {
        if (prevZoom === nextZoom) return prevZoom;
        const ratio = nextZoom / prevZoom;
        setOffset((prev) =>
          clampOffset(prev.x * ratio, prev.y * ratio, nextZoom)
        );
        return nextZoom;
      });
    },
    [clampOffset]
  );

  // Re-clamp if cropSize changes
  useEffect(() => {
    setOffset((prev) => clampOffset(prev.x, prev.y, zoom));
  }, [clampOffset, zoom]);

  const handleStagePointerDown = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (!naturalSize || busy || exporting) return;
    if (event.button !== 0 && event.pointerType === "mouse") return;
    event.currentTarget.setPointerCapture(event.pointerId);
    dragRef.current = {
      pointerId: event.pointerId,
      startX: event.clientX,
      startY: event.clientY,
      originX: offset.x,
      originY: offset.y,
    };
    setDragging(true);
  };

  const handleStagePointerMove = (event: ReactPointerEvent<HTMLDivElement>) => {
    const drag = dragRef.current;
    if (!drag || drag.pointerId !== event.pointerId) return;
    const dx = event.clientX - drag.startX;
    const dy = event.clientY - drag.startY;
    setOffset(clampOffset(drag.originX + dx, drag.originY + dy, zoom));
  };

  const handleStagePointerUp = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (dragRef.current?.pointerId === event.pointerId) {
      if (event.currentTarget.hasPointerCapture(event.pointerId)) {
        event.currentTarget.releasePointerCapture(event.pointerId);
      }
      dragRef.current = null;
      setDragging(false);
    }
  };

  const handleWheel = (event: ReactWheelEvent<HTMLDivElement>) => {
    if (!naturalSize || busy || exporting) return;
    event.preventDefault();
    const delta = -event.deltaY * 0.0018;
    applyZoom(zoom + delta);
  };

  // Custom slider interactions
  const updateZoomFromClientX = useCallback(
    (clientX: number) => {
      const track = sliderTrackRef.current;
      if (!track) return;
      const rect = track.getBoundingClientRect();
      if (rect.width <= 0) return;
      const ratio = clamp((clientX - rect.left) / rect.width, 0, 1);
      applyZoom(MIN_ZOOM + ratio * (MAX_ZOOM - MIN_ZOOM));
    },
    [applyZoom]
  );

  const handleSliderPointerDown = (
    event: ReactPointerEvent<HTMLDivElement>
  ) => {
    if (!naturalSize || busy || exporting) return;
    event.currentTarget.setPointerCapture(event.pointerId);
    sliderDragRef.current = event.pointerId;
    updateZoomFromClientX(event.clientX);
  };

  const handleSliderPointerMove = (
    event: ReactPointerEvent<HTMLDivElement>
  ) => {
    if (sliderDragRef.current !== event.pointerId) return;
    updateZoomFromClientX(event.clientX);
  };

  const handleSliderPointerUp = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (sliderDragRef.current === event.pointerId) {
      if (event.currentTarget.hasPointerCapture(event.pointerId)) {
        event.currentTarget.releasePointerCapture(event.pointerId);
      }
      sliderDragRef.current = null;
    }
  };

  const handleSliderKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    if (!naturalSize || busy || exporting) return;
    if (event.key === "ArrowRight" || event.key === "ArrowUp") {
      event.preventDefault();
      applyZoom(zoom + ZOOM_STEP);
    } else if (event.key === "ArrowLeft" || event.key === "ArrowDown") {
      event.preventDefault();
      applyZoom(zoom - ZOOM_STEP);
    } else if (event.key === "Home") {
      event.preventDefault();
      applyZoom(MIN_ZOOM);
    } else if (event.key === "End") {
      event.preventDefault();
      applyZoom(MAX_ZOOM);
    }
  };

  const handleReset = () => {
    setZoom(1);
    setOffset({ x: 0, y: 0 });
  };

  const handleConfirm = async () => {
    const img = imgRef.current;
    if (!img || !naturalSize || busy || exporting) return;
    setExporting(true);
    setLoadError(null);
    try {
      const canvas = document.createElement("canvas");
      canvas.width = outputSize;
      canvas.height = outputSize;
      const ctx = canvas.getContext("2d");
      if (!ctx) {
        throw new Error("浏览器不支持画布裁剪，请更换浏览器重试。");
      }

      const scale = baseScale * zoom;
      const dispW = naturalSize.w * scale;
      const dispH = naturalSize.h * scale;
      const cropLeftDisp = dispW / 2 - offset.x - cropSize / 2;
      const cropTopDisp = dispH / 2 - offset.y - cropSize / 2;

      const sx = clamp(cropLeftDisp / scale, 0, naturalSize.w);
      const sy = clamp(cropTopDisp / scale, 0, naturalSize.h);
      const sSize = Math.min(
        cropSize / scale,
        naturalSize.w - sx,
        naturalSize.h - sy
      );

      ctx.clearRect(0, 0, outputSize, outputSize);
      ctx.imageSmoothingEnabled = true;
      ctx.imageSmoothingQuality = "high";
      ctx.drawImage(img, sx, sy, sSize, sSize, 0, 0, outputSize, outputSize);

      const exportBlob = (mime: string): Promise<Blob | null> =>
        new Promise((resolve) => canvas.toBlob(resolve, mime, 0.92));

      let blob = await exportBlob(outputType);
      if (!blob && outputType !== "image/png") {
        blob = await exportBlob("image/png");
      }
      if (!blob) {
        throw new Error("图片导出失败，请重新选择图片。");
      }

      const ext = blob.type === "image/webp" ? "webp" : "png";
      const resolvedName = fileName ?? `cropped.${ext}`;
      const file = new File([blob], resolvedName, { type: blob.type });
      const dataUrl = canvas.toDataURL(blob.type, 0.92);

      await onConfirm({ file, blob, dataUrl });
    } catch (error) {
      setLoadError(
        error instanceof Error ? error.message : "裁剪图片时发生错误。"
      );
    } finally {
      setExporting(false);
    }
  };

  if (!source) return null;

  const isBusy = busy || exporting;
  const zoomPercent = Math.round(zoom * 100);
  const sliderPercent = ((zoom - MIN_ZOOM) / (MAX_ZOOM - MIN_ZOOM)) * 100;
  const displayWidth = naturalSize ? naturalSize.w * baseScale : 0;
  const displayHeight = naturalSize ? naturalSize.h * baseScale : 0;

  return createPortal(
    <dialog
      ref={dialogRef}
      className="cropper-backdrop"
      aria-modal="true"
      aria-label={title}
      onCancel={(event) => {
        event.preventDefault();
        // Portal events otherwise bubble to the parent project editor.
        event.stopPropagation();
        if (!isBusy) onCancel();
      }}
      onMouseDown={(event) => {
        if (event.target === event.currentTarget && !isBusy) {
          onCancel();
        }
      }}
    >
      <div className="cropper-modal">
        <div className="cropper-head">
          <div>
            <h2>{title}</h2>
            <p>{subtitle}</p>
          </div>
          <button
            type="button"
            className="icon-button"
            onClick={onCancel}
            disabled={isBusy}
            aria-label="关闭裁剪弹窗"
          >
            <X size={19} />
          </button>
        </div>

        <div
          className={`cropper-stage-wrap ${dragging ? "is-dragging" : ""} ${
            !naturalSize ? "is-loading" : ""
          }`}
          onPointerDown={handleStagePointerDown}
          onPointerMove={handleStagePointerMove}
          onPointerUp={handleStagePointerUp}
          onPointerCancel={handleStagePointerUp}
          onWheel={handleWheel}
        >
          {imageUrl && (
            <img
              ref={imgRef}
              src={imageUrl}
              alt="待裁剪图片预览"
              className="cropper-img"
              draggable={false}
              crossOrigin="anonymous"
              style={
                naturalSize
                  ? {
                      width: `${displayWidth}px`,
                      height: `${displayHeight}px`,
                      transform: `translate(-50%, -50%) translate3d(${offset.x}px, ${offset.y}px, 0) scale(${zoom})`,
                    }
                  : { opacity: 0, width: 1, height: 1 }
              }
              onLoad={(event) => {
                const target = event.currentTarget;
                if (
                  target.naturalWidth > 8192 ||
                  target.naturalHeight > 8192 ||
                  target.naturalWidth * target.naturalHeight > 32000000
                ) {
                  setNaturalSize(null);
                  setLoadError(
                    "图片尺寸过大（单边最多 8192 像素、总计 3200 万像素），请先缩小图片。"
                  );
                } else if (
                  target.naturalWidth > 0 &&
                  target.naturalHeight > 0
                ) {
                  setNaturalSize({
                    w: target.naturalWidth,
                    h: target.naturalHeight,
                  });
                  setLoadError(null);
                } else {
                  setLoadError("无法读取图片尺寸，请更换有效图片文件。");
                }
              }}
              onError={() => {
                setLoadError(
                  "图片加载失败，请选择 PNG、JPEG 或 WebP 格式的图片。"
                );
              }}
            />
          )}

          {!naturalSize && !loadError && (
            <div className="loading" style={{ padding: 0 }}>
              <LoaderCircle className="spin" size={20} />
              <span>正在载入图片…</span>
            </div>
          )}

          <div
            className={`cropper-mask shape-${shape}`}
            style={{ width: cropSize, height: cropSize }}
            aria-hidden="true"
          >
            <div className="cropper-grid" />
          </div>
        </div>

        <div className="cropper-controls">
          <div className="cropper-zoom-row">
            <button
              type="button"
              className="cropper-zoom-btn"
              onClick={() => applyZoom(zoom - ZOOM_STEP)}
              disabled={!naturalSize || isBusy || zoom <= MIN_ZOOM}
              aria-label="缩小"
              title="缩小"
            >
              <ZoomOut size={15} />
            </button>

            <div
              ref={sliderTrackRef}
              className="cropper-slider"
              role="slider"
              tabIndex={0}
              aria-label="缩放比例"
              aria-valuemin={Math.round(MIN_ZOOM * 100)}
              aria-valuemax={Math.round(MAX_ZOOM * 100)}
              aria-valuenow={zoomPercent}
              onPointerDown={handleSliderPointerDown}
              onPointerMove={handleSliderPointerMove}
              onPointerUp={handleSliderPointerUp}
              onPointerCancel={handleSliderPointerUp}
              onKeyDown={handleSliderKeyDown}
            >
              <div className="cropper-slider-track">
                <div
                  className="cropper-slider-fill"
                  style={{ width: `${sliderPercent}%` }}
                />
              </div>
              <div
                className="cropper-slider-thumb"
                style={{ left: `${sliderPercent}%` }}
              />
            </div>

            <button
              type="button"
              className="cropper-zoom-btn"
              onClick={() => applyZoom(zoom + ZOOM_STEP)}
              disabled={!naturalSize || isBusy || zoom >= MAX_ZOOM}
              aria-label="放大"
              title="放大"
            >
              <ZoomIn size={15} />
            </button>

            <button
              type="button"
              className="cropper-zoom-btn"
              onClick={handleReset}
              disabled={
                !naturalSize ||
                isBusy ||
                (zoom === 1 && offset.x === 0 && offset.y === 0)
              }
              aria-label="重置位置与缩放"
              title="重置"
            >
              <RotateCcw size={14} />
            </button>
          </div>

          <div className="cropper-zoom-meta">
            <span>
              输出 1:1 方形 · {outputSize}×{outputSize}px
            </span>
            <span className="cropper-zoom-value">{zoomPercent}%</span>
          </div>
        </div>

        {loadError && (
          <div style={{ marginTop: 12 }}>
            <ErrorBox error={new Error(loadError)} />
          </div>
        )}

        <div className="cropper-actions">
          <button
            type="button"
            className="button secondary"
            onClick={onCancel}
            disabled={isBusy}
          >
            取消
          </button>
          <button
            type="button"
            className="button primary"
            onClick={handleConfirm}
            disabled={!naturalSize || isBusy}
          >
            {isBusy ? (
              <>
                <LoaderCircle className="spin" size={15} />
                处理中…
              </>
            ) : (
              <>
                <Check size={15} />
                {confirmLabel}
              </>
            )}
          </button>
        </div>
      </div>
    </dialog>,
    document.body
  );
}
