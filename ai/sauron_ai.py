#!/usr/bin/env python3
"""Sauron NVR — 100% Local Pluggable AI Micro-Worker (Zero Cloud, 127.0.0.1:8085)."""
from __future__ import annotations

import argparse, base64, collections, ctypes, email.parser, email.policy, glob, importlib, io, json, logging, math, os, platform, shutil, signal, sys, threading, time, urllib.parse
from dataclasses import dataclass, field
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any, Callable, Dict, Iterable, List, Optional, Sequence, Tuple

try:
    import numpy as np  # type: ignore
except ImportError:  # pragma: no cover
    np = None  # type: ignore
try:
    from PIL import Image, ImageDraw  # type: ignore
    Image.MAX_IMAGE_PIXELS = 8192 * 8192
except ImportError:  # pragma: no cover
    Image = ImageDraw = None  # type: ignore
try:
    import cv2  # type: ignore
except ImportError:  # pragma: no cover
    cv2 = None  # type: ignore

__version__, DEFAULT_HOST, DEFAULT_PORT = "1.0.0", "127.0.0.1", 8085
MAX_REQUEST_BYTES, MAX_IMAGE_DIM, MAX_CAMERA_STATES, MOTION_WINDOW_SECONDS = 16 * 1024 * 1024, 8192, 64, 30.0
SAURON_CATEGORIES = ("person", "face", "vehicle", "package", "pet")
COCO_CLASS_MAP: Dict[int, Tuple[str, str]] = {
    0: ("person", "Person"), 1: ("vehicle", "Bicycle"), 2: ("vehicle", "Car"), 3: ("vehicle", "Motorcycle"),
    5: ("vehicle", "Bus"), 7: ("vehicle", "Truck"), 14: ("pet", "Bird"), 15: ("pet", "Cat"), 16: ("pet", "Dog"),
    17: ("pet", "Horse"), 18: ("pet", "Sheep"), 19: ("pet", "Cow"), 21: ("pet", "Bear"),
    24: ("package", "Backpack"), 26: ("package", "Handbag"), 28: ("package", "Package"), 80: ("package", "Package"), 81: ("face", "Face"),
}
CORAL_DETECTOR_CANDIDATES = ("yolo26n_int8_edgetpu.tflite", "yolo26s_int8_edgetpu.tflite", "ssdlite_mobiledet_edgetpu.tflite", "detector_edgetpu.tflite", "detector.tflite")
CORAL_FACE_EMBED_CANDIDATES = ("ghostfacenet_int8_edgetpu.tflite", "mobilefacenet_int8_edgetpu.tflite", "face_embed_edgetpu.tflite", "face_embed.tflite")
ONNX_DETECTOR_CANDIDATES = ("yolo26n_int8.onnx", "yolo26n.onnx", "yolo26m.onnx", "yolo26l.onnx", "detector_int8.onnx", "detector.onnx")
ONNX_FACE_EMBED_CANDIDATES = ("adaface.onnx", "ghostfacenet.onnx", "w600k_r50.onnx", "face_embed.onnx")
CORAL_USB_IDS = {("1a6e", "089a"), ("18d1", "9302")}
MODERN_SIMD_FLAGS = frozenset({"avx2", "avx512f", "avx_vnni", "avx512_vnni", "neon", "asimd"})
LOGGER = logging.getLogger("sauron.ai")


class SimpleRGBImage:
    """Zero-dependency RGB image container used only when NumPy is unavailable."""
    def __init__(self, width: int, height: int, data: bytearray) -> None:
        w, h = int(width), int(height)
        if w <= 0 or h <= 0 or w > MAX_IMAGE_DIM or h > MAX_IMAGE_DIM:
            raise ValueError("Image dimensions must be positive and within safety cap")
        self.width, self.height, self.shape = w, h, (h, w, 3)
        if len(data) != self.width * self.height * 3:
            raise ValueError("RGB buffer size mismatch")
        self.data = data
    def copy(self) -> "SimpleRGBImage": return SimpleRGBImage(self.width, self.height, bytearray(self.data))
    def get_pixel(self, x: int, y: int) -> Tuple[int, int, int]:
        i = (y * self.width + x) * 3
        return (self.data[i], self.data[i + 1], self.data[i + 2])


@dataclass
class HostHardwareInfo:
    arch: str
    cpu_cores: int
    cpu_model: str
    simd: List[str] = field(default_factory=list)
    coral_devices: List[str] = field(default_factory=list)
    has_nvidia: bool = False
    has_amd_gpu: bool = False
    has_hailo: bool = False
    is_apple_silicon: bool = False
    can_run_local_ai: bool = False
    reason: str = ""

    def accelerators(self) -> List[str]:
        acc = []
        if self.coral_devices: acc.append("coral-edgetpu")
        if self.has_nvidia: acc.append("nvidia-cuda")
        if self.has_amd_gpu: acc.append("amd-rocm")
        if self.has_hailo: acc.append("hailo-npu")
        if self.is_apple_silicon: acc.append("apple-silicon")
        return acc

    def to_dict(self) -> Dict[str, Any]:
        return {
            "arch": self.arch, "cpuCores": self.cpu_cores, "cpuModel": self.cpu_model,
            "simd": list(self.simd), "coralDevices": list(self.coral_devices),
            "hasNvidia": self.has_nvidia, "hasAmdGpu": self.has_amd_gpu,
            "hasHailo": self.has_hailo, "isAppleSilicon": self.is_apple_silicon,
            "accelerators": self.accelerators(), "canRunLocalAi": self.can_run_local_ai, "reason": self.reason,
        }


def _parse_linux_cpuinfo(text: str) -> Tuple[str, List[str]]:
    model, fallback_proc, flags = "", "", set()
    wanted = {"sse4_2", "avx", "avx2", "avx512f", "avx_vnni", "avx512_vnni", "neon", "asimd", "fp16", "asimddp"}
    for line in text.splitlines():
        if ":" not in line:
            continue
        k, v = (p.strip() for p in line.split(":", 1))
        kl = k.lower()
        if not model and kl in ("model name", "hardware") and v:
            model = v
        elif not fallback_proc and kl == "processor" and v and not v.isdigit():
            fallback_proc = v
        if kl in ("flags", "features"):
            flags.update(tok for tok in v.lower().split() if tok in wanted)
    return model or fallback_proc, sorted(flags)


def _scan_coral_devices(dev_dir: str = "/dev", sys_usb_dir: str = "/sys/bus/usb/devices") -> List[str]:
    devices: List[str] = []
    try: devices.extend(f"pci:{i}" for i, _ in enumerate(sorted(glob.glob(os.path.join(dev_dir, "apex_*")))))
    except OSError: pass
    try:
        if os.path.isdir(sys_usb_dir):
            usb_idx = 0
            for entry in sorted(os.listdir(sys_usb_dir)):
                vp, pp = os.path.join(sys_usb_dir, entry, "idVendor"), os.path.join(sys_usb_dir, entry, "idProduct")
                if os.path.isfile(vp) and os.path.isfile(pp):
                    try:
                        if (Path(vp).read_text(encoding="utf-8", errors="ignore").strip().lower(), Path(pp).read_text(encoding="utf-8", errors="ignore").strip().lower()) in CORAL_USB_IDS:
                            devices.append(f"usb:{usb_idx}")
                            usb_idx += 1
                    except OSError: continue
    except OSError: pass
    return devices


def _detect_amd_rocm_hardware(dev_dir: str = "/dev", which_fn: Callable[[str], Optional[str]] = shutil.which) -> bool:
    return os.path.exists(os.path.join(dev_dir, "kfd")) or bool(which_fn("rocm-smi"))


def _detect_nvidia_hardware(dev_dir: str = "/dev", which_fn: Callable[[str], Optional[str]] = shutil.which, lib_probe: Optional[Callable[[str], bool]] = None) -> bool:
    if os.path.exists(os.path.join(dev_dir, "nvidia0")) or which_fn("nvidia-smi"): return True
    if lib_probe is not None: return bool(lib_probe("libnvidia-ml.so.1") or lib_probe("nvcuda.dll"))
    for lib_name in ("libnvidia-ml.so.1", "nvcuda.dll"):
        try: ctypes.CDLL(lib_name); return True
        except OSError: continue
    return False


def probe_host_hardware(
    env: Optional[Dict[str, str]] = None, proc_cpuinfo_path: str = "/proc/cpuinfo", dev_dir: str = "/dev",
    sys_usb_dir: str = "/sys/bus/usb/devices",
    platform_system: Optional[str] = None, platform_machine: Optional[str] = None, cpu_count: Optional[int] = None,
    which_fn: Callable[[str], Optional[str]] = shutil.which, lib_probe: Optional[Callable[[str], bool]] = None,
) -> HostHardwareInfo:
    env_map = os.environ if env is None else env
    sys_name, arch = (platform_system or platform.system()).lower(), (platform_machine or platform.machine() or "unknown").lower()
    cores, cpu_model, simd = (cpu_count if cpu_count is not None else (os.cpu_count() or 1)), (platform.processor() or arch), []
    if os.path.isfile(proc_cpuinfo_path):
        try:
            m, simd = _parse_linux_cpuinfo(Path(proc_cpuinfo_path).read_text(encoding="utf-8", errors="ignore"))
            if m: cpu_model = m
        except OSError: pass
    elif sys_name == "darwin" and arch in ("arm64", "aarch64"):
        simd = ["neon", "asimd"]

    coral = _scan_coral_devices(dev_dir, sys_usb_dir)
    has_nv = _detect_nvidia_hardware(dev_dir, which_fn, lib_probe)
    has_amd = _detect_amd_rocm_hardware(dev_dir, which_fn)
    has_hailo, is_apple, modern_simd = bool(glob.glob(os.path.join(dev_dir, "hailo*"))), (sys_name == "darwin" and arch in ("arm64", "aarch64")), sorted(set(simd) & MODERN_SIMD_FLAGS)
    en, force = env_map.get("SAURON_AI_ENABLE", "").strip().lower(), env_map.get("SAURON_AI_FORCE_ENABLE", "").strip().lower()
    if en in ("0", "false", "no", "off"): can_run, reason = False, "Disabled via SAURON_AI_ENABLE=0"
    elif force in ("1", "true", "yes", "on"): can_run, reason = True, "Explicitly enabled via SAURON_AI_FORCE_ENABLE=1"
    elif coral or has_nv or has_amd or has_hailo or is_apple: can_run, reason = True, "Dedicated local AI accelerator detected"
    elif modern_simd and cores >= 2: can_run, reason = True, f"Modern CPU SIMD ({','.join(modern_simd)}) with {cores} cores"
    else: can_run, reason = False, f"Low-power or pre-AVX2 host ({arch}, cores={cores}, simd={simd or ['none']}); entering lightweight standby"
    return HostHardwareInfo(arch, cores, cpu_model, simd, coral, has_nv, has_amd, has_hailo, is_apple, can_run, reason)


# --- Image Decoding (Decompression-Bomb Safe) & Privacy Mask Pre-Gate ---

def decode_image_bytes(raw_bytes: bytes) -> Any:
    if not raw_bytes or len(raw_bytes) < 4:
        raise ValueError("Empty or truncated image payload")
    if Image is not None:
        try:
            with Image.open(io.BytesIO(raw_bytes), formats=("JPEG", "PNG", "WEBP", "PPM")) as img:
                w, h = img.size  # Validate header dims BEFORE decode (blocks decompression bomb OOM!)
                if w <= 0 or h <= 0 or w > MAX_IMAGE_DIM or h > MAX_IMAGE_DIM:
                    raise ValueError(f"Image dimensions exceed {MAX_IMAGE_DIM}px safety cap")
                if cv2 is not None and np is not None:
                    bgr = cv2.imdecode(np.frombuffer(raw_bytes, dtype=np.uint8), cv2.IMREAD_COLOR)
                    if bgr is not None and bgr.size > 0 and bgr.shape[0] <= MAX_IMAGE_DIM and bgr.shape[1] <= MAX_IMAGE_DIM:
                        return cv2.cvtColor(bgr, cv2.COLOR_BGR2RGB)
                rgb = img.convert("RGB")
                return np.asarray(rgb, dtype=np.uint8).copy() if np is not None else SimpleRGBImage(w, h, bytearray(rgb.tobytes()))
        except ValueError: raise
        except Exception as exc:
            if not raw_bytes.startswith(b"P6"): raise ValueError(f"Failed to decode image bytes: {exc}") from exc
    if raw_bytes.startswith(b"P6"):
        return _decode_ppm_p6(raw_bytes)
    if cv2 is not None and np is not None:
        bgr = cv2.imdecode(np.frombuffer(raw_bytes, dtype=np.uint8), cv2.IMREAD_COLOR)
        if bgr is not None and bgr.size > 0:
            if bgr.shape[0] > MAX_IMAGE_DIM or bgr.shape[1] > MAX_IMAGE_DIM:
                raise ValueError(f"Image dimensions exceed {MAX_IMAGE_DIM}px safety cap")
            return cv2.cvtColor(bgr, cv2.COLOR_BGR2RGB)
    raise ValueError("No image decoder available (install Pillow or opencv-python-headless)")


def _decode_ppm_p6(raw: bytes) -> Any:
    tokens, idx, n = [], 0, len(raw)
    while len(tokens) < 4 and idx < n:
        while idx < n and raw[idx] in b" \t\r\n": idx += 1
        if idx < n and raw[idx] == ord("#"):
            while idx < n and raw[idx] != ord("\n"): idx += 1
            continue
        start = idx
        while idx < n and raw[idx] not in b" \t\r\n#": idx += 1
        if idx > start: tokens.append(raw[start:idx])
    if len(tokens) < 4 or tokens[0] != b"P6": raise ValueError("Invalid P6 PPM header")
    w, h, maxv = int(tokens[1]), int(tokens[2]), int(tokens[3])
    if w <= 0 or h <= 0 or w > MAX_IMAGE_DIM or h > MAX_IMAGE_DIM or maxv != 255: raise ValueError("Unsupported PPM parameters")
    if idx < n and raw[idx] in b" \t\r\n": idx += 1
    payload = raw[idx : idx + w * h * 3]
    if len(payload) < w * h * 3: raise ValueError("Truncated PPM pixel data")
    return np.frombuffer(payload, dtype=np.uint8).reshape((h, w, 3)).copy() if np is not None else SimpleRGBImage(w, h, bytearray(payload))


def _parse_finite_float(val: Any, default: Optional[float] = None, lo: Optional[float] = None, hi: Optional[float] = None) -> float:
    if val is None or val == "":
        if default is not None:
            return default
        raise ValueError("Missing numeric value")
    if isinstance(val, bool):
        raise ValueError("Boolean is not a valid number")
    x = float(val)
    if not math.isfinite(x):
        raise ValueError("Non-finite numeric value is not permitted")
    if lo is not None:
        x = max(lo, x)
    if hi is not None:
        x = min(hi, x)
    return x


def _clamp_pct(v: Any) -> float:
    return _parse_finite_float(v, lo=0.0, hi=100.0)


def _parse_single_polygon(poly: Any) -> List[Tuple[float, float]]:
    if isinstance(poly, str):
        pts = []
        for tok in poly.replace(";", " ").split():
            if len(p := tok.split(",")) == 2:
                try: pts.append((_clamp_pct(p[0]), _clamp_pct(p[1])))
                except ValueError: pass
        return pts
    if isinstance(poly, dict): return [] if poly.get("enabled") is False else _parse_single_polygon(poly.get("points", []))
    if isinstance(poly, (list, tuple)):
        pts = []
        for item in poly:
            try:
                if isinstance(item, (list, tuple)) and len(item) >= 2: pts.append((_clamp_pct(item[0]), _clamp_pct(item[1])))
                elif isinstance(item, dict) and "x" in item and "y" in item: pts.append((_clamp_pct(item["x"]), _clamp_pct(item["y"])))
            except (TypeError, ValueError): pass
        return pts
    return []


def normalize_polygons(raw: Any) -> List[List[Tuple[float, float]]]:
    if not raw: return []
    if isinstance(raw, str):
        try: raw = json.loads(raw)
        except json.JSONDecodeError:
            pts = _parse_single_polygon(raw)
            return [pts] if len(pts) >= 3 else []
    return [pts for item in raw if len(pts := _parse_single_polygon(item)) >= 3] if isinstance(raw, (list, tuple)) else []


@dataclass
class DetectionZone:
    name: str
    points: List[Tuple[float, float]]
    classes: Optional[set[str]] = None
    enabled: bool = True


def normalize_detection_zones(raw: Any) -> List[DetectionZone]:
    if not raw: return []
    if isinstance(raw, str):
        try: raw = json.loads(raw)
        except json.JSONDecodeError: return []
    if not isinstance(raw, (list, tuple)): return []
    zones: List[DetectionZone] = []
    for idx, item in enumerate(raw):
        if isinstance(item, dict):
            if item.get("enabled") is False or str(item.get("type", "")).lower() == "privacy": continue
            if len(pts := _parse_single_polygon(item.get("points", []))) >= 3:
                rc = item.get("classes")
                zones.append(DetectionZone(str(item.get("name") or item.get("id") or f"zone-{idx}"), pts, {str(c).strip().lower() for c in rc if str(c).strip()} if rc else None, True))
        elif len(pts := _parse_single_polygon(item)) >= 3:
            zones.append(DetectionZone(f"zone-{idx}", pts))
    return zones


def point_in_polygon(x: float, y: float, polygon: Sequence[Tuple[float, float]]) -> bool:
    if len(polygon) < 3: return False
    inside, (x1, y1) = False, polygon[-1]
    for x2, y2 in polygon:
        if (y1 > y) != (y2 > y) and x < x1 + (y - y1) * (x2 - x1) / (y2 - y1): inside = not inside
        x1, y1 = x2, y2
    return inside


def _scanline_spans(height: int, width: int, polygons: Sequence[Sequence[Tuple[float, float]]]) -> Iterable[Tuple[int, int, int]]:
    sx, sy = max(1, width - 1) / 100.0, max(1, height - 1) / 100.0
    for poly in polygons:
        if len(verts := [(x * sx, y * sy) for x, y in poly]) < 3: continue
        ys = [p[1] for p in verts]
        for row in range(max(0, int(math.floor(min(ys)))), min(height - 1, int(math.ceil(max(ys)))) + 1):
            y_s, xs, (x1, y1) = row + 0.5, [], verts[-1]
            for x2, y2 in verts:
                if (y1 > y_s) != (y2 > y_s): xs.append(x1 + (y_s - y1) * (x2 - x1) / (y2 - y1))
                x1, y1 = x2, y2
            xs.sort()
            for i in range(0, len(xs) - 1, 2):
                c0, c1 = max(0, int(math.ceil(xs[i] - 0.5))), min(width - 1, int(math.floor(xs[i + 1] - 0.5)))
                if c1 >= c0: yield row, c0, c1


def _scanline_fill_polygons_numpy(height: int, width: int, polygons: Sequence[Sequence[Tuple[float, float]]]) -> Any:
    mask = np.zeros((height, width), dtype=bool)
    for row, c0, c1 in _scanline_spans(height, width, polygons): mask[row, c0 : c1 + 1] = True
    return mask


def rasterize_polygon_mask(height: int, width: int, polygons: Sequence[Sequence[Tuple[float, float]]]) -> Any:
    if np is not None:
        if not polygons: return np.zeros((height, width), dtype=bool)
        sx, sy = max(1, width - 1) / 100.0, max(1, height - 1) / 100.0
        if cv2 is not None:
            canvas = np.zeros((height, width), dtype=np.uint8)
            if cv_polys := [np.array([[int(round(x * sx)), int(round(y * sy))] for x, y in p], dtype=np.int32) for p in polygons if len(p) >= 3]:
                cv2.fillPoly(canvas, cv_polys, 1)
            return canvas.astype(bool)
        if Image is not None and ImageDraw is not None:
            m_img = Image.new("L", (width, height), 0)
            draw = ImageDraw.Draw(m_img)
            for p in polygons:
                if len(p) >= 3: draw.polygon([(int(round(x * sx)), int(round(y * sy))) for x, y in p], fill=1)
            return np.asarray(m_img, dtype=np.uint8) > 0
        return _scanline_fill_polygons_numpy(height, width, polygons)
    rows = [bytearray(width) for _ in range(height)]
    for row, c0, c1 in _scanline_spans(height, width, polygons): rows[row][c0 : c1 + 1] = b"\x01" * (c1 - c0 + 1)
    return rows


def apply_privacy_masks(frame: Any, raw_privacy_masks: Any) -> Tuple[Any, Any, int]:
    """Hard privacy pre-gate: zeroes masked polygons to RGB (0,0,0) BEFORE inference."""
    polys, h, w = normalize_polygons(raw_privacy_masks), int(frame.shape[0]), int(frame.shape[1])
    if np is not None and isinstance(frame, np.ndarray):
        out = frame.copy()
        if not polys: return out, np.zeros((h, w), dtype=bool), 0
        mask = rasterize_polygon_mask(h, w, polys)
        out[mask] = 0
        return out, mask, int(np.count_nonzero(mask))
    if isinstance(frame, SimpleRGBImage):
        out, mask_rows, cnt = frame.copy(), rasterize_polygon_mask(h, w, polys), 0
        for y in range(h):
            rm, off = mask_rows[y], y * w * 3
            for x in range(w):
                if rm[x]:
                    i = off + x * 3
                    out.data[i : i + 3] = b"\x00\x00\x00"
                    cnt += 1
        return out, mask_rows, cnt
    raise TypeError(f"Unsupported frame type: {type(frame)!r}")


def _is_box_privacy_masked(det: Dict[str, Any], mask: Any, width: int, height: int) -> bool:
    if mask is None: return False
    x, y, w, h = float(det["x"]), float(det["y"]), float(det["w"]), float(det["h"])
    cx, cy = max(0, min(width - 1, int(round((x + w * 0.5) * (width - 1) / 100.0)))), max(0, min(height - 1, int(round((y + h * 0.5) * (height - 1) / 100.0))))
    if np is not None and isinstance(mask, np.ndarray):
        if not np.any(mask): return False
        if bool(mask[cy, cx]): return True
        x0, y0 = max(0, min(width - 1, int(math.floor(x * width / 100.0)))), max(0, min(height - 1, int(math.floor(y * height / 100.0))))
        x1, y1 = max(x0 + 1, min(width, int(math.ceil((x + w) * width / 100.0)))), max(y0 + 1, min(height, int(math.ceil((y + h) * height / 100.0))))
        reg = mask[y0:y1, x0:x1]
        return reg.size > 0 and (float(np.count_nonzero(reg)) / float(reg.size)) >= 0.50
    return isinstance(mask, list) and height > 0 and bool(mask[cy][cx])


def filter_detections(detections: Sequence[Dict[str, Any]], privacy_mask: Any, width: int, height: int, detection_zones: Sequence[DetectionZone], requested_classes: Optional[set[str]] = None) -> Tuple[List[Dict[str, Any]], int, int]:
    kept, masked_out, zone_out = [], 0, 0
    for det in detections:
        cat = str(det.get("category", "")).strip().lower()
        if requested_classes and cat not in requested_classes: continue
        if _is_box_privacy_masked(det, privacy_mask, width, height): masked_out += 1; continue
        if detection_zones:
            cx, cy, bot_y = float(det["x"]) + float(det["w"]) * 0.5, float(det["y"]) + float(det["h"]) * 0.5, min(100.0, float(det["y"]) + float(det["h"]))
            if not any(z.enabled and (not z.classes or cat in z.classes) and (point_in_polygon(cx, cy, z.points) or point_in_polygon(cx, bot_y, z.points)) for z in detection_zones):
                zone_out += 1; continue
        kept.append(dict(det))
    return kept, masked_out, zone_out


# --- Face Embedding & Cosine Similarity ---

def l2_normalize(vector: Sequence[float]) -> List[float]:
    vals = [_parse_finite_float(v) for v in vector]
    norm = math.sqrt(sum(v * v for v in vals))
    return [0.0] * len(vals) if norm <= 1e-12 else [round(v / norm, 6) for v in vals]


def cosine_similarity(vec_a: Sequence[float], vec_b: Sequence[float]) -> float:
    if not vec_a or not vec_b or len(vec_a) != len(vec_b): return 0.0
    if np is not None:
        a, b = np.asarray(vec_a, dtype=np.float64), np.asarray(vec_b, dtype=np.float64)
        if not (np.all(np.isfinite(a)) and np.all(np.isfinite(b))):
            return 0.0
        denom = float(np.linalg.norm(a) * np.linalg.norm(b))
        return 0.0 if denom <= 1e-12 else max(-1.0, min(1.0, float(np.dot(a, b) / denom)))
    a_vals = [float(x) for x in vec_a]
    b_vals = [float(y) for y in vec_b]
    if not (all(math.isfinite(x) for x in a_vals) and all(math.isfinite(y) for y in b_vals)):
        return 0.0
    dot = sum(x * y for x, y in zip(a_vals, b_vals))
    denom = math.sqrt(sum(x ** 2 for x in a_vals)) * math.sqrt(sum(y ** 2 for y in b_vals))
    return 0.0 if denom <= 1e-12 else max(-1.0, min(1.0, dot / denom))


def match_face_vault(embedding: Sequence[float], vault: Any, threshold: float = 0.55, top_k: int = 5) -> Dict[str, Any]:
    entries: List[Tuple[str, str, Sequence[float]]] = []
    if isinstance(vault, dict):
        for k, v in vault.items():
            if isinstance(v, (list, tuple)): entries.append((str(k), str(k), v))
            elif isinstance(v, dict): entries.append((str(v.get("id") or v.get("personId") or k), str(v.get("name") or k), v.get("embedding") or v.get("vector") or []))
    elif isinstance(vault, (list, tuple)):
        for i, item in enumerate(vault):
            if isinstance(item, dict):
                pid = str(item.get("personId") or item.get("person_id") or item.get("id") or f"person-{i}")
                entries.append((pid, str(item.get("name") or pid), item.get("embedding") or item.get("vector") or []))
    scored = sorted(({"personId": pid, "name": name, "similarity": round(sim, 4), "matched": sim >= threshold}
                     for pid, name, vec in entries if vec and len(vec) == len(embedding) for sim in (cosine_similarity(embedding, vec),)),
                    key=lambda x: x["similarity"], reverse=True)
    top = scored[: max(1, int(top_k))]
    best = top[0] if top else None
    summary = ({"matched": True, "personId": best["personId"], "name": best["name"], "similarity": best["similarity"], "threshold": threshold}
               if best and best["matched"] else {"matched": False, "personId": None, "name": None, "similarity": best["similarity"] if best else 0.0, "threshold": threshold})
    return {"match": summary, "matches": top}


def _resize_rgb(frame: Any, tw: int, th: int) -> Any:
    if np is not None and isinstance(frame, np.ndarray):
        h, w = frame.shape[:2]
        if w == tw and h == th: return frame
        if cv2 is not None: return cv2.resize(frame, (tw, th), interpolation=cv2.INTER_AREA)
        if Image is not None: return np.asarray(Image.fromarray(frame).resize((tw, th), Image.Resampling.BILINEAR), dtype=np.uint8)
        return frame[np.ix_(np.linspace(0, h - 1, th).astype(np.int32), np.linspace(0, w - 1, tw).astype(np.int32))]
    if isinstance(frame, SimpleRGBImage):
        out = bytearray(tw * th * 3)
        for ty in range(th):
            sy = min(frame.height - 1, int(ty * frame.height / th))
            for tx in range(tw):
                s, d = (sy * frame.width + min(frame.width - 1, int(tx * frame.width / tw))) * 3, (ty * tw + tx) * 3
                out[d : d + 3] = frame.data[s : s + 3]
        return SimpleRGBImage(tw, th, out)
    raise TypeError("Unsupported frame type for resize")


def compute_local_face_descriptor_128d(frame: Any) -> List[float]:
    resized = _resize_rgb(frame, 64, 64)
    if np is None or not isinstance(resized, np.ndarray):
        feats: List[float] = []
        for cy in range(4):
            for cx in range(4):
                rs = gs = bs = 0.0
                for yy in range(cy * 16, (cy + 1) * 16, 2):
                    for xx in range(cx * 16, (cx + 1) * 16, 2):
                        r, g, b = resized.get_pixel(xx, yy)
                        rs += r / 255.0; gs += g / 255.0; bs += b / 255.0
                feats.extend([rs / 64, gs / 64, bs / 64, (rs - bs) / 64, (gs - rs) / 64, (bs - gs) / 64, (rs + gs) / 128, (gs + bs) / 128])
        return l2_normalize(feats)
    rgb = resized.astype(np.float32) / 255.0
    r, g, b = rgb[:, :, 0], rgb[:, :, 1], rgb[:, :, 2]
    y_luma = 0.299 * r + 0.587 * g + 0.114 * b
    cb, cr = -0.168736 * r - 0.331264 * g + 0.5 * b, 0.5 * r - 0.418688 * g - 0.081312 * b
    y_norm = (y_luma - float(np.mean(y_luma))) / (float(np.std(y_luma)) + 1e-5)
    yy, xx = np.mgrid[0:64, 0:64]
    ellip = np.exp(-(((xx - 31.5) / 24.0) ** 2 + ((yy - 31.5) / 28.0) ** 2))
    gx, gy = np.zeros_like(y_norm), np.zeros_like(y_norm)
    gx[:, 1:-1], gy[1:-1, :] = y_norm[:, 2:] - y_norm[:, :-2], y_norm[2:, :] - y_norm[:-2, :]
    mag, bins = np.hypot(gx, gy) * ellip, np.clip(((np.arctan2(gy, gx) + math.pi) % math.pi / math.pi * 4.0).astype(np.int32), 0, 3)
    feats = []
    for gy_i in range(4):
        y0, y1 = gy_i * 16, (gy_i + 1) * 16
        for gx_i in range(4):
            x0, x1 = gx_i * 16, (gx_i + 1) * 16
            wc, mc, bc = ellip[y0:y1, x0:x1], mag[y0:y1, x0:x1], bins[y0:y1, x0:x1]
            ws = float(np.sum(wc)) + 1e-6
            feats.extend(float(np.sum(mc[bc == bi])) / ws for bi in range(4))
            feats.extend([float(np.sum(y_norm[y0:y1, x0:x1] * wc)) / ws, float(np.sum(cb[y0:y1, x0:x1] * wc)) / ws * 2.5, float(np.sum(cr[y0:y1, x0:x1] * wc)) / ws * 2.5, float(np.std(y_norm[y0:y1, x0:x1]))])
    return l2_normalize(feats)


# --- Neural Post-Processing & Pluggable Backends ---

def _nms_boxes(boxes: List[Tuple[float, float, float, float, float, int]], iou_t: float = 0.45) -> List[Tuple[float, float, float, float, float, int]]:
    kept: List[Tuple[float, float, float, float, float, int]] = []
    for c in sorted(boxes, key=lambda b: b[4], reverse=True):
        if all(c[5] != k[5] or ((inter := max(0.0, min(c[2], k[2]) - max(c[0], k[0])) * max(0.0, min(c[3], k[3]) - max(c[1], k[1]))) <= 0)
               or (inter / max(1e-9, (c[2] - c[0]) * (c[3] - c[1]) + (k[2] - k[0]) * (k[3] - k[1]) - inter)) < iou_t for k in kept):
            kept.append(c)
    return kept


def _decode_yolo_output(raw_out: Any, in_w: int, in_h: int, conf_t: float, prov: str, infer_ms: float, cmap: Dict[int, Tuple[str, str]] = COCO_CLASS_MAP) -> List[Dict[str, Any]]:
    if np is None: return []
    arr = np.asarray(raw_out, dtype=np.float32)
    if arr.ndim == 3: arr = arr[0]
    if arr.ndim != 2 or arr.size == 0: return []
    parsed: List[Tuple[float, float, float, float, float, int]] = []
    if arr.shape[1] == 6:
        for r in arr:
            sc = float(r[4])
            if not math.isfinite(sc) or sc < conf_t or not math.isfinite(float(r[5])): continue
            cid = int(round(float(r[5])))
            if cid not in cmap: continue
            x1, y1, x2, y2 = (float(r[i]) for i in range(4))
            if not all(math.isfinite(v) for v in (x1, y1, x2, y2)): continue
            if max(abs(x1), abs(y1), abs(x2), abs(y2)) <= 1.5: x1, x2, y1, y2 = x1 * in_w, x2 * in_w, y1 * in_h, y2 * in_h
            parsed.append((x1, y1, x2, y2, sc, cid))
    else:
        mat = arr.T if 5 <= arr.shape[0] < arr.shape[1] else arr
        if mat.shape[1] < 5: return []
        for r in mat:
            cid = int(np.argmax(r[4:]))
            sc = float(r[4 + cid])
            if not math.isfinite(sc) or sc < conf_t or cid not in cmap: continue
            cx, cy, bw, bh = (float(r[i]) for i in range(4))
            if not all(math.isfinite(v) for v in (cx, cy, bw, bh)): continue
            if max(abs(cx), abs(cy), abs(bw), abs(bh)) <= 1.5: cx, bw, cy, bh = cx * in_w, bw * in_w, cy * in_h, bh * in_h
            parsed.append((cx - bw * 0.5, cy - bh * 0.5, cx + bw * 0.5, cy + bh * 0.5, sc, cid))
        parsed = _nms_boxes(parsed)
    out = []
    for x1, y1, x2, y2, sc, cid in parsed:
        x1p, y1p = max(0.0, min(100.0, x1 / max(1, in_w) * 100)), max(0.0, min(100.0, y1 / max(1, in_h) * 100))
        x2p, y2p = max(0.0, min(100.0, x2 / max(1, in_w) * 100)), max(0.0, min(100.0, y2 / max(1, in_h) * 100))
        cat, lbl = cmap[cid]
        out.append({"category": cat, "label": lbl, "confidence": round(max(0.0, min(1.0, sc)), 4), "x": round(x1p, 2), "y": round(y1p, 2), "w": round(max(0.1, x2p - x1p), 2), "h": round(max(0.1, y2p - y1p), 2), "inferMs": round(infer_ms, 2), "provider": prov})
    return out


def _find_model_file(models_dir: Path, candidates: Sequence[str]) -> Optional[Path]:
    if not models_dir.is_dir(): return None
    return next((p for name in candidates if (p := models_dir / name).is_file() and p.stat().st_size > 0), None)


def _load_custom_class_map(models_dir: Path) -> Dict[int, Tuple[str, str]]:
    cmap, lp = dict(COCO_CLASS_MAP), models_dir / "labels.json"
    if lp.is_file():
        try:
            if isinstance(raw := json.loads(lp.read_text(encoding="utf-8")), dict):
                for k, v in raw.items():
                    if isinstance(v, dict) and (cat := str(v.get("category", "")).lower()) in SAURON_CATEGORIES: cmap[int(k)] = (cat, str(v.get("label", cat.title())))
                    elif isinstance(v, str) and (low := v.strip().lower()) in SAURON_CATEGORIES: cmap[int(k)] = (low, low.title())
        except Exception: pass
    return cmap


class BaseDetectorBackend:
    provider, ready, standby = "standby", False, True
    def __init__(self) -> None: self.models_loaded: List[str] = []; self._lock = threading.Lock()
    def detect(self, masked_frame: Any, privacy_mask: Any, camera_id: Optional[str], conf_threshold: float) -> Tuple[List[Dict[str, Any]], float]: return [], 0.0
    def embed_face(self, face_frame: Any) -> Tuple[List[float], str, float]:
        t0 = time.perf_counter()
        return compute_local_face_descriptor_128d(face_frame), "local-hog-face-128d", (time.perf_counter() - t0) * 1000.0


class StandbyBackend(BaseDetectorBackend):
    def __init__(self, reason: str = "Standby") -> None: super().__init__(); self.reason = reason


class CoralEdgeTPUBackend(BaseDetectorBackend):
    provider, ready, standby = "coral-edgetpu", True, False
    def __init__(self, interpreter_cls: Any, load_delegate_fn: Callable[..., Any], coral_devices: Sequence[str], models_dir: Path, class_map: Dict[int, Tuple[str, str]]) -> None:
        super().__init__()
        self._class_map = class_map
        det_model = _find_model_file(models_dir, CORAL_DETECTOR_CANDIDATES)
        if det_model is None: raise FileNotFoundError("No Edge TPU .tflite detector model found")
        lib = "edgetpu.dll" if sys.platform == "win32" else ("libedgetpu.1.dylib" if sys.platform == "darwin" else "libedgetpu.so.1")
        def mk_del(dev: Optional[str]) -> Any:
            return load_delegate_fn(lib, {"device": dev}) if dev else load_delegate_fn(lib)
        tpu0, tpu1 = (coral_devices[0] if coral_devices else None), (coral_devices[1] if len(coral_devices) > 1 else (coral_devices[0] if coral_devices else None))
        self._det_interp = interpreter_cls(model_path=str(det_model), experimental_delegates=[mk_del(tpu0)])
        self._det_interp.allocate_tensors()
        self._det_in, self._det_out = self._det_interp.get_input_details()[0], self._det_interp.get_output_details()
        self.models_loaded.append(det_model.stem)
        self._face_interp = None
        if (em := _find_model_file(models_dir, CORAL_FACE_EMBED_CANDIDATES)) is not None:
            try:
                self._face_interp = interpreter_cls(model_path=str(em), experimental_delegates=[mk_del(tpu1)])
                self._face_interp.allocate_tensors()
                self._emb_in, self._emb_out = self._face_interp.get_input_details()[0], self._face_interp.get_output_details()
                self.models_loaded.append(em.stem)
            except Exception as exc: LOGGER.warning("Coral face embedding skipped: %s", exc); self._face_interp = None

    @staticmethod
    def _prep(frame: Any, details: Dict[str, Any]) -> Tuple[Any, int, int]:
        in_h, in_w = int(details["shape"][1]), int(details["shape"][2])
        arr, dt = np.asarray(_resize_rgb(frame, in_w, in_h)), details["dtype"]
        if dt == np.uint8: t = arr.astype(np.uint8)[None, ...]
        elif dt == np.int8:
            sc, zp = details.get("quantization", (0.0, 0))
            t = (np.clip(np.round((arr.astype(np.float32) / 255.0) / sc + zp), -128, 127).astype(np.int8) if sc and sc > 0 else (arr.astype(np.int16) - 128).astype(np.int8))[None, ...]
        else: t = (arr.astype(np.float32) / 255.0)[None, ...]
        return t, in_w, in_h

    @staticmethod
    def _dequant(raw: Any, d: Dict[str, Any]) -> Any:
        arr, (sc, zp) = np.asarray(raw, dtype=np.float32), d.get("quantization", (0.0, 0))
        return (arr - float(zp)) * float(sc) if sc and sc > 0 and d["dtype"] in (np.uint8, np.int8) else arr

    def detect(self, masked_frame: Any, privacy_mask: Any, camera_id: Optional[str], conf_threshold: float) -> Tuple[List[Dict[str, Any]], float]:
        if np is None or self._det_interp is None: return [], 0.0
        t0 = time.perf_counter()
        with self._lock:
            tensor, in_w, in_h = self._prep(masked_frame, self._det_in)
            self._det_interp.set_tensor(self._det_in["index"], tensor)
            self._det_interp.invoke()
            outputs = [self._dequant(self._det_interp.get_tensor(od["index"]), od) for od in self._det_out]
        infer_ms = (time.perf_counter() - t0) * 1000.0
        if len(outputs) >= 3 and outputs[0].ndim == 3 and outputs[0].shape[-1] == 4:
            boxes, classes, scores, dets = outputs[0][0], outputs[1][0], outputs[2][0], []
            for i in range(min(int(outputs[3][0]) if len(outputs) >= 4 else len(scores), len(scores))):
                sc, cid = float(scores[i]), int(round(float(classes[i])))
                if sc < conf_threshold or cid not in self._class_map: continue
                ymin, xmin, ymax, xmax = (max(0.0, min(1.0, float(v))) for v in boxes[i])
                cat, lbl = self._class_map[cid]
                dets.append({"category": cat, "label": lbl, "confidence": round(sc, 4), "x": round(xmin * 100, 2), "y": round(ymin * 100, 2), "w": round(max(0.1, (xmax - xmin) * 100), 2), "h": round(max(0.1, (ymax - ymin) * 100), 2), "inferMs": round(infer_ms, 2), "provider": self.provider})
            return dets, infer_ms
        return _decode_yolo_output(outputs[0], in_w, in_h, conf_threshold, self.provider, infer_ms, self._class_map), infer_ms

    def embed_face(self, face_frame: Any) -> Tuple[List[float], str, float]:
        if np is None or self._face_interp is None: return super().embed_face(face_frame)
        t0 = time.perf_counter()
        with self._lock:
            tensor, _, _ = self._prep(face_frame, self._emb_in)
            self._face_interp.set_tensor(self._emb_in["index"], tensor)
            self._face_interp.invoke()
            raw = self._dequant(self._face_interp.get_tensor(self._emb_out[0]["index"]), self._emb_out[0])
        return l2_normalize(raw.reshape(-1).tolist()), (self.models_loaded[1] if len(self.models_loaded) > 1 else "coral-face-embed"), (time.perf_counter() - t0) * 1000.0


class OnnxRuntimeBackend(BaseDetectorBackend):
    ready, standby = True, False
    def __init__(self, ort: Any, provider_name: str, ort_providers: Sequence[Any], models_dir: Path, class_map: Dict[int, Tuple[str, str]], cpu_cores: int = 4) -> None:
        super().__init__()
        self.provider, self._class_map = provider_name, class_map
        det_model = _find_model_file(models_dir, ONNX_DETECTOR_CANDIDATES)
        if det_model is None: raise FileNotFoundError("No ONNX detector model found")
        opts = ort.SessionOptions()
        opts.intra_op_num_threads, opts.inter_op_num_threads = min(4, max(1, cpu_cores // 2)), 1
        if hasattr(ort, "GraphOptimizationLevel"): opts.graph_optimization_level = ort.GraphOptimizationLevel.ORT_ENABLE_ALL
        self._det_sess = ort.InferenceSession(str(det_model), sess_options=opts, providers=list(ort_providers))
        self._det_in = self._det_sess.get_inputs()[0]
        self.models_loaded.append(det_model.stem)
        self._emb_sess = None
        if (em := _find_model_file(models_dir, ONNX_FACE_EMBED_CANDIDATES)) is not None:
            try:
                self._emb_sess = ort.InferenceSession(str(em), sess_options=opts, providers=list(ort_providers))
                self._emb_in = self._emb_sess.get_inputs()[0]
                self.models_loaded.append(em.stem)
            except Exception as exc: LOGGER.warning("ONNX face embedding skipped: %s", exc)

    @staticmethod
    def _prep(frame: Any, shape: Sequence[Any], default_sz: int = 640) -> Tuple[Any, int, int]:
        nchw = len(shape) == 4 and shape[1] == 3
        ih_i, iw_i = (2, 3) if nchw else (1, 2)
        in_h = int(shape[ih_i]) if len(shape) == 4 and isinstance(shape[ih_i], int) and shape[ih_i] > 0 else default_sz
        in_w = int(shape[iw_i]) if len(shape) == 4 and isinstance(shape[iw_i], int) and shape[iw_i] > 0 else default_sz
        arr = np.asarray(_resize_rgb(frame, in_w, in_h), dtype=np.float32) / 255.0
        return (arr.transpose(2, 0, 1) if nchw else arr)[None, ...], in_w, in_h

    def detect(self, masked_frame: Any, privacy_mask: Any, camera_id: Optional[str], conf_threshold: float) -> Tuple[List[Dict[str, Any]], float]:
        if np is None or self._det_sess is None: return [], 0.0
        t0 = time.perf_counter()
        with self._lock:
            t, w, h = self._prep(masked_frame, self._det_in.shape, 640)
            outs = self._det_sess.run(None, {self._det_in.name: t})
        ms = (time.perf_counter() - t0) * 1000.0
        return _decode_yolo_output(outs[0], w, h, conf_threshold, self.provider, ms, self._class_map), ms

    def embed_face(self, face_frame: Any) -> Tuple[List[float], str, float]:
        if np is None or self._emb_sess is None: return super().embed_face(face_frame)
        t0 = time.perf_counter()
        with self._lock:
            t, _, _ = self._prep(face_frame, self._emb_in.shape, 112)
            outs = self._emb_sess.run(None, {self._emb_in.name: (t - 0.5) / 0.5})
        return l2_normalize(np.asarray(outs[0], dtype=np.float32).reshape(-1).tolist()), (self.models_loaded[1] if len(self.models_loaded) > 1 else "onnx-face-embed"), (time.perf_counter() - t0) * 1000.0


class MotionContourBackend(BaseDetectorBackend):
    ready, standby = True, False
    def __init__(self, use_opencv: bool = True) -> None:
        super().__init__()
        self._use_cv = bool(use_opencv and cv2 is not None and np is not None)
        self.provider = "opencv-motion" if self._use_cv else "numpy-motion"
        self._bg: "collections.OrderedDict[str, Tuple[Any, float]]" = collections.OrderedDict()
        self._face_cascade = None
        if self._use_cv:
            try:
                cp = os.path.join(cv2.data.haarcascades, "haarcascade_frontalface_default.xml")
                if os.path.isfile(cp) and not (casc := cv2.CascadeClassifier(cp)).empty(): self._face_cascade = casc
            except Exception: pass

    @staticmethod
    def _gray(frame: Any) -> Any:
        return cv2.cvtColor(frame, cv2.COLOR_RGB2GRAY) if cv2 is not None else (0.299 * frame[:, :, 0].astype(np.float32) + 0.587 * frame[:, :, 1].astype(np.float32) + 0.114 * frame[:, :, 2].astype(np.float32)).astype(np.uint8)

    @staticmethod
    def _blobs_numpy(bw: Any, min_area: int) -> List[Tuple[int, int, int, int, int]]:
        h, w, vis, blobs = bw.shape[0], bw.shape[1], np.zeros(bw.shape, dtype=bool), []
        for sy, sx in zip(*[a.tolist() for a in np.nonzero(bw)]):
            if vis[sy, sx]: continue
            stack, vis[sy, sx], x0, x1, y0, y1, area = [(sy, sx)], True, sx, sx, sy, sy, 0
            while stack:
                cy, cx = stack.pop(); area += 1
                x0, x1, y0, y1 = min(x0, cx), max(x1, cx), min(y0, cy), max(y1, cy)
                for ny, nx in ((cy - 1, cx), (cy + 1, cx), (cy, cx - 1), (cy, cx + 1)):
                    if 0 <= ny < h and 0 <= nx < w and not vis[ny, nx] and bw[ny, nx]: vis[ny, nx] = True; stack.append((ny, nx))
            if area >= min_area: blobs.append((x0, y0, x1 - x0 + 1, y1 - y0 + 1, area))
        return blobs

    @staticmethod
    def _classify(wp: float, hp: float, yp: float, temporal: bool) -> Tuple[str, str]:
        aspect, area, cy, suf = wp / max(hp, 0.1), wp * hp / 100.0, yp + hp * 0.5, (" (Motion)" if temporal else " (Contour)")
        if aspect >= 1.45 and area >= 3.5: return "vehicle", "Vehicle" + suf
        if aspect <= 0.80 and hp >= 12.0: return "person", "Person" + suf
        if area < 4.5 and cy >= 52.0 and 0.65 <= aspect <= 1.45: return "package", "Package" + suf
        if area < 5.5 and aspect > 1.2: return "pet", "Pet" + suf
        return "person", "Person" + suf

    def detect(self, masked_frame: Any, privacy_mask: Any, camera_id: Optional[str], conf_threshold: float) -> Tuple[List[Dict[str, Any]], float]:
        if np is None or not isinstance(masked_frame, np.ndarray): return [], 0.0
        t0, (oh, ow) = time.perf_counter(), masked_frame.shape[:2]
        ww, wh = min(ow, 160), max(1, int(round(oh * (min(ow, 160) / max(1, ow)))))
        gray = self._gray(_resize_rgb(masked_frame, ww, wh))
        if privacy_mask is not None and isinstance(privacy_mask, np.ndarray) and np.any(privacy_mask):
            sm = cv2.resize(privacy_mask.astype(np.uint8), (ww, wh), interpolation=cv2.INTER_NEAREST) > 0 if cv2 is not None else privacy_mask[np.ix_(np.linspace(0, oh - 1, wh).astype(np.int32), np.linspace(0, ow - 1, ww).astype(np.int32))]
        else: sm = np.zeros((wh, ww), dtype=bool)
        gray[sm] = 0
        with self._lock:
            now, temporal = time.monotonic(), False
            prev = self._bg.get(camera_id) if camera_id else None
            if camera_id and prev is not None and (now - prev[1]) <= MOTION_WINDOW_SECONDS and prev[0].shape == gray.shape:
                pg = prev[0]; pg[sm] = 0
                diff = np.abs(gray.astype(np.int16) - pg.astype(np.int16)).astype(np.uint8); diff[sm] = 0; temporal = True
                self._bg[camera_id] = ((0.80 * pg.astype(np.float32) + 0.20 * gray.astype(np.float32)).astype(np.uint8), now)
                self._bg.move_to_end(camera_id)
            elif camera_id:
                self._bg[camera_id] = (gray, now); self._bg.move_to_end(camera_id)
                while len(self._bg) > MAX_CAMERA_STATES: self._bg.popitem(last=False)
        if not temporal:
            unmasked = gray[~sm]
            if unmasked.size == 0: return [], (time.perf_counter() - t0) * 1000.0
            diff = np.abs(gray.astype(np.float32) - float(np.median(unmasked))).astype(np.uint8); diff[sm] = 0
        thresh, min_a, max_a, blobs = (22 if temporal else 38), max(6, int(ww * wh * 0.004)), int(ww * wh * 0.55), []
        if self._use_cv and cv2 is not None:
            bl = cv2.GaussianBlur(diff, (5, 5), 0); bl[sm] = 0
            _, bw = cv2.threshold(bl, thresh, 255, cv2.THRESH_BINARY)
            bw = cv2.morphologyEx(bw, cv2.MORPH_CLOSE, np.ones((3, 3), dtype=np.uint8)); bw[sm] = 0
            for cnt in cv2.findContours(bw, cv2.RETR_EXTERNAL, cv2.CHAIN_APPROX_SIMPLE)[0]:
                if min_a <= (a := int(cv2.contourArea(cnt))) <= max_a: blobs.append((*cv2.boundingRect(cnt), a))
        else:
            blobs = [b for b in self._blobs_numpy((diff >= thresh) & (~sm), min_a) if b[4] <= max_a]
        dets: List[Dict[str, Any]] = []
        if self._use_cv and self._face_cascade is not None and ow >= 64 and oh >= 64:
            try:
                for fx, fy, fw, fh in self._face_cascade.detectMultiScale(self._gray(masked_frame), 1.15, 4, minSize=(24, 24)):
                    dets.append({"category": "face", "label": "Face", "confidence": 0.72, "x": round(fx / ow * 100, 2), "y": round(fy / oh * 100, 2), "w": round(fw / ow * 100, 2), "h": round(fh / oh * 100, 2), "inferMs": 0.0, "provider": self.provider})
            except Exception: pass
        for bx, by, bwp, bhp, area in blobs:
            xp, yp, wp, hp, roi = bx / ww * 100, by / wh * 100, bwp / ww * 100, bhp / wh * 100, diff[by : by + bhp, bx : bx + bwp]
            md = float(np.mean(roi[roi >= thresh])) if np.any(roi >= thresh) else float(thresh)
            if (conf := min(0.92, max(0.35, 0.35 + (md - thresh) / 140.0 + min(0.20, area / (ww * wh))))) < conf_threshold: continue
            cat, lbl = self._classify(wp, hp, yp, temporal)
            dets.append({"category": cat, "label": lbl, "confidence": round(conf, 4), "x": round(xp, 2), "y": round(yp, 2), "w": round(wp, 2), "h": round(hp, 2), "inferMs": 0.0, "provider": self.provider})
        ms = (time.perf_counter() - t0) * 1000.0
        for d in dets: d["inferMs"] = round(ms, 2)
        return dets, ms


# --- Dynamic Provider Router & Engine ---

def select_best_provider_plan(hw: HostHardwareInfo, has_litert: bool, has_coral_models: bool, ort_providers: Sequence[str], has_onnx_models: bool, has_opencv: bool, has_numpy: bool, preferred_provider: str = "auto") -> Tuple[str, List[str]]:
    pref = (preferred_provider or "auto").strip().lower()
    if pref == "standby" or not hw.can_run_local_ai: return "standby", ["standby"]
    ort_set, avail = set(ort_providers or []), []
    if hw.coral_devices and has_litert and has_coral_models: avail.append("coral-edgetpu")
    if hw.has_nvidia and "TensorrtExecutionProvider" in ort_set and has_onnx_models: avail.append("nvidia-tensorrt")
    if hw.has_nvidia and "CUDAExecutionProvider" in ort_set and has_onnx_models: avail.append("nvidia-cuda")
    if hw.has_amd_gpu and "ROCMExecutionProvider" in ort_set and has_onnx_models: avail.append("amd-rocm")
    if "OpenVINOExecutionProvider" in ort_set and has_onnx_models: avail.append("intel-openvino")
    if "CPUExecutionProvider" in ort_set and has_onnx_models: avail.append("cpu-onnx")
    if has_opencv and has_numpy: avail.append("opencv-motion")
    if has_numpy: avail.append("numpy-motion")
    if not avail: return "standby", ["standby"]
    if pref != "auto":
        aliases = {"coral": "coral-edgetpu", "edgetpu": "coral-edgetpu", "tensorrt": "nvidia-tensorrt", "cuda": "nvidia-cuda", "nvidia": "nvidia-tensorrt" if "nvidia-tensorrt" in avail else "nvidia-cuda", "rocm": "amd-rocm", "amd": "amd-rocm", "openvino": "intel-openvino", "cpu": "cpu-onnx", "onnx": "cpu-onnx", "opencv": "opencv-motion", "motion": "opencv-motion" if "opencv-motion" in avail else "numpy-motion", "numpy": "numpy-motion"}
        if (tgt := aliases.get(pref, pref)) in avail: return tgt, avail
    return avail[0], avail


class LocalAIEngine:
    def __init__(self, models_dir: Optional[str] = None, hw: Optional[HostHardwareInfo] = None, env: Optional[Dict[str, str]] = None, import_fn: Callable[[str], Any] = importlib.import_module) -> None:
        self._env = os.environ if env is None else env
        self.models_dir = Path(models_dir or self._env.get("SAURON_MODELS_DIR", "/data/models"))
        self.hw = hw if hw is not None else probe_host_hardware(env=self._env)
        self._import_fn, self.available_providers, self.backend = import_fn, [], StandbyBackend("Initializing")
        self._infer_sem, self._req_lock, self._req_count = threading.Semaphore(2), threading.Lock(), 0
        self._init_backend()

    def _inc_requests(self) -> None:
        with self._req_lock:
            self._req_count += 1

    def _init_backend(self) -> None:
        pref = self._env.get("SAURON_AI_PROVIDER", "auto").strip().lower()
        if not self.hw.can_run_local_ai or pref == "standby":
            self.backend, self.available_providers = StandbyBackend(self.hw.reason or "Standby"), ["standby"]; return
        cmap, litert, ort, ort_provs = _load_custom_class_map(self.models_dir), None, None, []
        for mod_name in ("ai_edge_litert.interpreter", "tflite_runtime.interpreter"):
            try:
                m = self._import_fn(mod_name)
                if getattr(m, "Interpreter", None) and getattr(m, "load_delegate", None): litert = (m.Interpreter, m.load_delegate); break
            except Exception: continue
        try: ort = self._import_fn("onnxruntime"); ort_provs = list(ort.get_available_providers())
        except Exception: pass
        sel, avail = select_best_provider_plan(self.hw, litert is not None, _find_model_file(self.models_dir, CORAL_DETECTOR_CANDIDATES) is not None, ort_provs, _find_model_file(self.models_dir, ONNX_DETECTOR_CANDIDATES) is not None, cv2 is not None, np is not None, pref)
        self.available_providers = avail
        ort_map: Dict[str, List[Any]] = {
            "nvidia-tensorrt": [("TensorrtExecutionProvider", {"trt_fp16_enable": True}), "CUDAExecutionProvider", "CPUExecutionProvider"],
            "nvidia-cuda": ["CUDAExecutionProvider", "CPUExecutionProvider"],
            "amd-rocm": ["ROCMExecutionProvider", "CPUExecutionProvider"],
            "intel-openvino": [("OpenVINOExecutionProvider", {"device_type": "CPU"}), "CPUExecutionProvider"],
            "cpu-onnx": ["CPUExecutionProvider"],
        }
        for cand in [sel] + [p for p in avail if p != sel]:
            try:
                if cand == "coral-edgetpu" and litert: self.backend = CoralEdgeTPUBackend(litert[0], litert[1], self.hw.coral_devices, self.models_dir, cmap); return
                if cand in ort_map and ort is not None: self.backend = OnnxRuntimeBackend(ort, cand, ort_map[cand], self.models_dir, cmap, self.hw.cpu_cores); return
                if cand == "opencv-motion" and cv2 is not None and np is not None: self.backend = MotionContourBackend(True); return
                if cand == "numpy-motion" and np is not None: self.backend = MotionContourBackend(False); return
                if cand == "standby": self.backend = StandbyBackend("No active inference runtime"); return
            except Exception as exc: LOGGER.warning("Provider %s init failed: %s", cand, exc)
        self.backend = StandbyBackend("All providers fell back to standby")

    def health(self) -> Dict[str, Any]:
        with self._req_lock:
            reqs_served = self._req_count
        return {"ok": True, "provider": self.backend.provider, "modelsLoaded": list(self.backend.models_loaded), "ready": bool(self.backend.ready), "standby": bool(self.backend.standby), "availableProviders": list(self.available_providers), "hardware": self.hw.to_dict(), "requestsServed": reqs_served, "version": __version__}

    def detect_image(self, image_bytes: bytes, privacy_masks: Any = None, detection_zones: Any = None, classes: Optional[Iterable[str]] = None, camera_id: Optional[str] = None, confidence_threshold: float = 0.35) -> Dict[str, Any]:
        self._inc_requests()
        norm_polys = normalize_polygons(privacy_masks)
        if self.backend.standby:
            return {"detections": [], "maskedOutCount": 0, "maskedPixels": 0, "privacyMaskApplied": bool(norm_polys), "provider": self.backend.provider, "standby": True, "inferMs": 0.0}
        conf_t = _parse_finite_float(confidence_threshold, default=0.35, lo=0.0, hi=1.0)
        with self._infer_sem:
            frame = decode_image_bytes(image_bytes)
            h, w = int(frame.shape[0]), int(frame.shape[1])
            pmask, mpix = None, 0
            if norm_polys:
                frame, pmask, mpix = apply_privacy_masks(frame, norm_polys)
            raw_dets, ms = self.backend.detect(frame, pmask, camera_id, conf_t)
            req_cls = {str(c).strip().lower() for c in classes if str(c).strip()} if classes else None
            kept, mo, zf = filter_detections(raw_dets, pmask, w, h, normalize_detection_zones(detection_zones), req_cls)
        return {"detections": kept, "maskedOutCount": mo, "zoneFilteredCount": zf, "maskedPixels": mpix, "privacyMaskApplied": mpix > 0, "provider": self.backend.provider, "inferMs": round(ms, 2), "width": w, "height": h}

    def embed_face_image(self, image_bytes: bytes, vault: Any = None, threshold: float = 0.55) -> Dict[str, Any]:
        self._inc_requests()
        if self.backend.standby:
            return {"ok": False, "standby": True, "provider": self.backend.provider, "error": "AI worker is in standby mode"}
        thresh = _parse_finite_float(threshold, default=0.55, lo=-1.0, hi=1.0)
        with self._infer_sem: emb, model, ms = self.backend.embed_face(decode_image_bytes(image_bytes))
        mr = match_face_vault(emb, vault or [], thresh)
        return {"ok": True, "embedding": emb, "dimensions": len(emb), "normalized": True, "provider": self.backend.provider, "model": model, "inferMs": round(ms, 2), "match": mr["match"], "matches": mr["matches"]}


# --- Hardened Loopback HTTP Server (127.0.0.1:8085) ---

def _parse_json_maybe(val: Any) -> Any:
    if isinstance(val, (bytes, bytearray)): val = val.decode("utf-8", errors="replace")
    if isinstance(val, str):
        if not (s := val.strip()): return None
        try: return json.loads(s)
        except json.JSONDecodeError: return s
    return val


def _extract_image_and_config(headers: Any, query: Dict[str, List[str]], body: bytes) -> Tuple[Optional[bytes], Dict[str, Any]]:
    ct, cfg, img = str(headers.get("Content-Type", "") or "").replace("\r", "").replace("\n", ""), {}, None
    if isinstance(hc := _parse_json_maybe(headers.get("X-Sauron-Config")), dict): cfg.update(hc)
    for hn, key in (("X-Privacy-Masks", "privacy_masks"), ("X-Detection-Zones", "detection_zones"), ("X-Classes", "classes"), ("X-Camera-Id", "camera_id"), ("X-Confidence", "confidence_threshold"), ("X-Face-Vault", "vault"), ("X-Match-Threshold", "threshold")):
        if (v := headers.get(hn)) is not None: cfg[key] = _parse_json_maybe(v)
    for qk, qv in query.items():
        if qv: cfg.setdefault(qk, _parse_json_maybe(qv[0]))
    ctl = ct.lower()
    if "multipart/form-data" in ctl:
        msg = email.parser.BytesParser(policy=email.policy.default).parsebytes(f"Content-Type: {ct}\r\nMIME-Version: 1.0\r\n\r\n".encode("utf-8") + body)
        if msg.is_multipart():
            for idx, part in enumerate(msg.iter_parts()):
                if idx >= 32:
                    raise ValueError("Multipart request exceeds maximum of 32 parts")
                key, pl = str(part.get_param("name", header="content-disposition") or "").strip().lower(), part.get_payload(decode=True) or b""
                if part.get_filename() or key in ("image", "frame", "file", "jpeg", "photo"):
                    if img is None and pl: img = pl
                elif key in ("config", "metadata", "meta"):
                    if isinstance(p := _parse_json_maybe(pl), dict): cfg.update(p)
                elif key: cfg[key] = _parse_json_maybe(pl)
    elif "application/json" in ctl:
        if isinstance(pb := _parse_json_maybe(body), dict):
            cfg.update(pb)
            if isinstance(b64 := pb.get("image_b64") or pb.get("image") or pb.get("frame_b64"), str) and b64.strip():
                img = base64.b64decode(b64.split(",", 1)[1] if "," in b64 else b64)
    elif body: img = body
    return img, cfg


class BoundedThreadingHTTPServer(ThreadingHTTPServer):
    """ThreadingHTTPServer with bounded concurrent worker threads."""
    daemon_threads = True
    request_queue_size = 32
    max_workers = 16

    def __init__(self, server_address: Tuple[str, int], handler_cls: type[BaseHTTPRequestHandler]) -> None:
        self._conn_sem = threading.Semaphore(self.max_workers)
        super().__init__(server_address, handler_cls)

    def process_request_thread(self, request: Any, client_address: Any) -> None:
        try:
            super().process_request_thread(request, client_address)
        finally:
            self._conn_sem.release()

    def process_request(self, request: Any, client_address: Any) -> None:
        self._conn_sem.acquire()
        try:
            super().process_request(request, client_address)
        except Exception:
            self._conn_sem.release()
            raise


def make_request_handler(engine: LocalAIEngine) -> type[BaseHTTPRequestHandler]:
    class SauronAIHandler(BaseHTTPRequestHandler):
        protocol_version, timeout = "HTTP/1.1", 30
        def log_message(self, fmt: str, *args: Any) -> None: LOGGER.debug("%s - %s", self.address_string(), fmt % args)
        def _send_json(self, status: int, payload: Dict[str, Any]) -> None:
            data = json.dumps(payload, separators=(",", ":"), allow_nan=False).encode("utf-8")
            self.send_response(status)
            self.send_header("Content-Type", "application/json; charset=utf-8")
            self.send_header("X-Content-Type-Options", "nosniff")
            self.send_header("Content-Length", str(len(data)))
            self.send_header("Cache-Control", "no-store")
            self.end_headers()
            self.wfile.write(data)
        def _read_body(self) -> Optional[bytes]:
            if self.headers.get("Transfer-Encoding"):
                self.close_connection = True
                self._send_json(HTTPStatus.LENGTH_REQUIRED, {"ok": False, "error": "Content-Length is required (chunked transfer unsupported)"})
                return None
            if (raw_len := self.headers.get("Content-Length")) is None: return b""
            try: n = int(raw_len)
            except ValueError:
                self.close_connection = True
                self._send_json(HTTPStatus.BAD_REQUEST, {"ok": False, "error": "Invalid Content-Length"})
                return None
            if n < 0 or n > MAX_REQUEST_BYTES:
                self.close_connection = True
                self._send_json(HTTPStatus.REQUEST_ENTITY_TOO_LARGE, {"ok": False, "error": f"Payload exceeds {MAX_REQUEST_BYTES} byte limit"})
                return None
            if n == 0:
                return b""
            data = self.rfile.read(n)
            if len(data) != n:
                self.close_connection = True
                self._send_json(HTTPStatus.BAD_REQUEST, {"ok": False, "error": "Truncated request body"})
                return None
            return data
        def do_GET(self) -> None:
            if urllib.parse.urlsplit(self.path).path in ("/health", "/healthz", "/"): self._send_json(HTTPStatus.OK, engine.health())
            else: self._send_json(HTTPStatus.NOT_FOUND, {"ok": False, "error": "Not found"})
        def do_POST(self) -> None:
            parsed = urllib.parse.urlsplit(self.path)
            if (body := self._read_body()) is None: return
            query = urllib.parse.parse_qs(parsed.query)
            try:
                if parsed.path == "/detect":
                    img, cfg = _extract_image_and_config(self.headers, query, body)
                    if not img and not engine.backend.standby: self._send_json(HTTPStatus.BAD_REQUEST, {"ok": False, "error": "Missing image payload"}); return
                    raw_cls = _parse_json_maybe(cfg.get("classes"))
                    cls = [str(c).strip().lower() for c in raw_cls if str(c).strip()] if isinstance(raw_cls, list) else ([c.strip().lower() for c in raw_cls.split(",") if c.strip()] if isinstance(raw_cls, str) else None)
                    cid = cfg.get("camera_id", cfg.get("cameraId"))
                    raw_conf = cfg.get("confidence_threshold") if "confidence_threshold" in cfg else cfg.get("confidenceThreshold")
                    conf = _parse_finite_float(raw_conf, default=0.35, lo=0.0, hi=1.0)
                    self._send_json(HTTPStatus.OK, engine.detect_image(img or b"", cfg.get("privacy_masks", cfg.get("privacyMasks")), cfg.get("detection_zones", cfg.get("detectionZones")), cls or None, str(cid) if cid is not None else None, conf))
                elif parsed.path == "/embed-face":
                    if engine.backend.standby:
                        self._send_json(HTTPStatus.SERVICE_UNAVAILABLE, {"ok": False, "standby": True, "provider": engine.backend.provider, "error": "AI worker is in standby mode"})
                        return
                    img, cfg = _extract_image_and_config(self.headers, query, body)
                    if not img: self._send_json(HTTPStatus.BAD_REQUEST, {"ok": False, "error": "Missing face image payload"}); return
                    vault = cfg.get("vault") or cfg.get("known_faces") or cfg.get("knownFaces") or cfg.get("faces")
                    thresh = _parse_finite_float(cfg.get("threshold"), default=0.55, lo=-1.0, hi=1.0)
                    self._send_json(HTTPStatus.OK, engine.embed_face_image(img, vault, thresh))
                elif parsed.path == "/match-face":
                    pl = _parse_json_maybe(body)
                    if not isinstance(pl, dict) or not isinstance(pl.get("embedding"), list): self._send_json(HTTPStatus.BAD_REQUEST, {"ok": False, "error": "JSON body must include 'embedding' list"}); return
                    emb = [_parse_finite_float(v) for v in pl["embedding"]]
                    vault = pl.get("vault") or pl.get("known_faces") or pl.get("knownFaces") or pl.get("faces") or []
                    thresh = _parse_finite_float(pl.get("threshold"), default=0.55, lo=-1.0, hi=1.0)
                    self._send_json(HTTPStatus.OK, {"ok": True, **match_face_vault(emb, vault, thresh)})
                else: self._send_json(HTTPStatus.NOT_FOUND, {"ok": False, "error": "Not found"})
            except (ValueError, TypeError) as exc: self._send_json(HTTPStatus.BAD_REQUEST, {"ok": False, "error": str(exc)})
            except Exception: LOGGER.exception("Unhandled %s error", parsed.path); self._send_json(HTTPStatus.INTERNAL_SERVER_ERROR, {"ok": False, "error": "Internal worker error"})
    return SauronAIHandler


def create_server(host: str = DEFAULT_HOST, port: int = DEFAULT_PORT, engine: Optional[LocalAIEngine] = None) -> Tuple[BoundedThreadingHTTPServer, LocalAIEngine]:
    eng = engine if engine is not None else LocalAIEngine()
    srv = BoundedThreadingHTTPServer((host, port), make_request_handler(eng))
    return srv, eng


def main(argv: Optional[Sequence[str]] = None) -> int:
    ap = argparse.ArgumentParser(description="Sauron NVR 100% Local Pluggable AI Micro-Worker")
    ap.add_argument("--host", default=os.environ.get("SAURON_AI_HOST", DEFAULT_HOST))
    ap.add_argument("--port", type=int, default=int(os.environ.get("SAURON_AI_PORT", str(DEFAULT_PORT))))
    ap.add_argument("--models-dir", default=os.environ.get("SAURON_MODELS_DIR", "/data/models"))
    ap.add_argument("--log-level", default=os.environ.get("SAURON_AI_LOG_LEVEL", "INFO"))
    args = ap.parse_args(argv)
    logging.basicConfig(level=getattr(logging, str(args.log_level).upper(), logging.INFO), format="%(asctime)s [sauron-ai] %(levelname)s %(message)s")
    if args.host not in ("127.0.0.1", "::1", "localhost"):
        LOGGER.warning("Binding AI worker to non-loopback address %s; ensure network firewall/isolation is in place", args.host)
    srv, eng = create_server(args.host, args.port, LocalAIEngine(models_dir=args.models_dir))
    h = eng.health()
    LOGGER.info("Listening on http://%s:%d | provider=%s | ready=%s | models=%s", args.host, args.port, h["provider"], h["ready"], h["modelsLoaded"])
    stopping = threading.Event()
    def _handle_signal(_sig: int, _frame: Any) -> None:
        if not stopping.is_set():
            stopping.set()
            threading.Thread(target=srv.shutdown, daemon=True).start()
    for sig in (signal.SIGINT, getattr(signal, "SIGTERM", None)):
        if sig is not None:
            try: signal.signal(sig, _handle_signal)
            except Exception: pass
    try: srv.serve_forever(poll_interval=0.25)
    finally: srv.server_close()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
