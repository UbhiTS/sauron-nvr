#!/usr/bin/env python3
"""
Unit & HTTP integration tests for Sauron NVR 100% Local Pluggable AI Worker (sauron_ai.py).

Runs cleanly under BOTH `pytest` and stdlib `python -m unittest` (even in zero-dependency
environments where NumPy/Pillow are absent, exercising JPEG tests whenever Pillow+NumPy are present).
"""

from __future__ import annotations

import base64
import io
import json
import math
import os
import sys
import tempfile
import threading
import types
import unittest
import urllib.error
import urllib.request
from pathlib import Path
from typing import Any, Dict, List, Optional, Tuple

# Allow running from repo root or ai/ directly
AI_DIR = Path(__file__).resolve().parent
if str(AI_DIR) not in sys.path:
    sys.path.insert(0, str(AI_DIR))

import sauron_ai as ai  # noqa: E402

HAS_NUMPY = ai.np is not None
HAS_PIL = ai.Image is not None


# ---------------------------------------------------------------------------
# Synthetic Image & Mock Runtime Helpers
# ---------------------------------------------------------------------------


def make_ppm_bytes(width: int, height: int, rgb: Tuple[int, int, int] = (120, 120, 120)) -> bytes:
    header = f"P6\n{width} {height}\n255\n".encode("ascii")
    return header + bytes(rgb) * (width * height)


def make_jpeg_from_array(arr: Any, quality: int = 95) -> bytes:
    assert ai.Image is not None and ai.np is not None
    img = ai.Image.fromarray(arr.astype(ai.np.uint8), mode="RGB")
    buf = io.BytesIO()
    img.save(buf, format="JPEG", quality=quality)
    return buf.getvalue()


def make_synthetic_scene(
    width: int = 200,
    height: int = 200,
    bg: Tuple[int, int, int] = (120, 120, 120),
    rects: Optional[List[Tuple[int, int, int, int, Tuple[int, int, int]]]] = None,
) -> Any:
    """Create HxWx3 uint8 RGB scene with optional bright rectangles (x0, y0, x1, y1, rgb)."""
    assert ai.np is not None
    arr = ai.np.zeros((height, width, 3), dtype=ai.np.uint8)
    arr[:, :] = bg
    for x0, y0, x1, y1, color in rects or []:
        arr[y0:y1, x0:x1] = color
    return arr


def make_synthetic_face_jpeg(
    seed: int = 1, brightness_shift: int = 0, size: int = 96
) -> bytes:
    """Generate distinct deterministic face-like RGB crops with eyes, nose, mouth, and skin tone."""
    assert ai.np is not None and ai.Image is not None
    arr = ai.np.zeros((size, size, 3), dtype=ai.np.uint8)
    if seed == 1:
        # Person A: warm skin tone, dark arched brows, wide eyes, dark hair top
        arr[:, :] = (40, 48, 60)
        arr[14:84, 20:76] = (210, 165, 138)
        arr[6:26, 18:78] = (32, 24, 20)  # hair
        arr[36:44, 30:42] = (25, 25, 30)  # left eye
        arr[36:44, 54:66] = (25, 25, 30)  # right eye
        arr[46:60, 44:52] = (175, 130, 108)  # nose
        arr[66:73, 35:61] = (150, 72, 72)  # mouth
    else:
        # Person B: cooler pale background, bearded chin, glasses frame, diagonal lighting
        arr[:, :] = (170, 185, 195)
        arr[16:82, 24:72] = (155, 118, 96)
        arr[10:22, 24:72] = (180, 145, 70)  # blond hair
        arr[34:47, 26:45] = (18, 22, 28)  # left glasses lens
        arr[34:47, 51:70] = (18, 22, 28)  # right glasses lens
        arr[39:42, 45:51] = (20, 20, 20)  # bridge
        arr[60:82, 24:72] = (45, 35, 28)  # full beard

    if brightness_shift != 0:
        shifted = ai.np.clip(arr.astype(ai.np.int16) + brightness_shift, 0, 255).astype(ai.np.uint8)
        arr = shifted
    return make_jpeg_from_array(arr, quality=92)


def http_request(
    url: str,
    method: str = "GET",
    data: Optional[bytes] = None,
    headers: Optional[Dict[str, str]] = None,
) -> Tuple[int, Dict[str, Any]]:
    req = urllib.request.Request(url, data=data, headers=headers or {}, method=method)
    try:
        with urllib.request.urlopen(req, timeout=5.0) as resp:
            return resp.status, json.loads(resp.read().decode("utf-8"))
    except urllib.error.HTTPError as err:
        with err:
            return err.code, json.loads(err.read().decode("utf-8"))


def build_multipart(
    boundary: str,
    files: Dict[str, Tuple[str, str, bytes]],
    fields: Dict[str, str],
) -> Tuple[str, bytes]:
    chunks: List[bytes] = []
    b = boundary.encode("ascii")
    for name, val in fields.items():
        chunks.append(
            b"--" + b + b"\r\n"
            + f'Content-Disposition: form-data; name="{name}"\r\n\r\n'.encode("utf-8")
            + val.encode("utf-8")
            + b"\r\n"
        )
    for name, (filename, ctype, payload) in files.items():
        chunks.append(
            b"--" + b + b"\r\n"
            + f'Content-Disposition: form-data; name="{name}"; filename="{filename}"\r\n'.encode("utf-8")
            + f"Content-Type: {ctype}\r\n\r\n".encode("utf-8")
            + payload
            + b"\r\n"
        )
    chunks.append(b"--" + b + b"--\r\n")
    return f"multipart/form-data; boundary={boundary}", b"".join(chunks)


# ---------------------------------------------------------------------------
# 1. Irregular Polygon Privacy Mask Pre-Gate & Zone Filtering Tests
# ---------------------------------------------------------------------------


class TestIrregularPrivacyMaskPreGate(unittest.TestCase):
    def test_concave_l_shape_polygon_zeroes_arms_preserves_notch(self) -> None:
        """Irregular concave L-shaped polygon MUST zero interior arm pixels and leave concave notch untouched."""
        # L-shaped polygon in 0..100% coordinates:
        # Top arm: x in [10, 80], y in [10, 35]
        # Left vertical arm: x in [10, 35], y in [35, 90]
        # Concave notch (MUST stay unmasked): x in [45, 75], y in [50, 80]
        l_poly = [[[10, 10], [80, 10], [80, 35], [35, 35], [35, 90], [10, 90]]]

        if HAS_NUMPY:
            frame = make_synthetic_scene(width=100, height=100, bg=(200, 150, 100))
            masked, mask_bool, count = ai.apply_privacy_masks(frame, l_poly)

            self.assertGreater(count, 2500)
            # Inside top arm -> exact (0, 0, 0)
            self.assertEqual(tuple(masked[20, 60].tolist()), (0, 0, 0))
            self.assertTrue(bool(mask_bool[20, 60]))
            # Inside left vertical arm -> exact (0, 0, 0)
            self.assertEqual(tuple(masked[70, 20].tolist()), (0, 0, 0))
            self.assertTrue(bool(mask_bool[70, 20]))
            # Inside concave notch -> MUST remain untouched!
            self.assertEqual(tuple(masked[65, 60].tolist()), (200, 150, 100))
            self.assertFalse(bool(mask_bool[65, 60]))
            # Outside L-shape -> untouched
            self.assertEqual(tuple(masked[5, 5].tolist()), (200, 150, 100))
            # Original input array not mutated
            self.assertEqual(tuple(frame[20, 60].tolist()), (200, 150, 100))

            # Verify pure-NumPy scanline rasterizer matches concave shape accurately too
            scan_mask = ai._scanline_fill_polygons_numpy(100, 100, ai.normalize_polygons(l_poly))
            self.assertTrue(bool(scan_mask[20, 60]))
            self.assertTrue(bool(scan_mask[70, 20]))
            self.assertFalse(bool(scan_mask[65, 60]))
        else:
            # Pure-Python SimpleRGBImage verification
            frame = ai.SimpleRGBImage(100, 100, bytearray([200, 150, 100] * 10000))
            masked, _mask_rows, count = ai.apply_privacy_masks(frame, l_poly)
            self.assertGreater(count, 2500)
            self.assertEqual(masked.get_pixel(60, 20), (0, 0, 0))
            self.assertEqual(masked.get_pixel(20, 70), (0, 0, 0))
            self.assertEqual(masked.get_pixel(60, 65), (200, 150, 100))

    @unittest.skipUnless(HAS_NUMPY and HAS_PIL, "Requires NumPy and Pillow for JPEG decode")
    def test_privacy_mask_applied_before_detector_inference_runs(self) -> None:
        """
        Attach a spy neural backend to prove masked pixels are strictly (0, 0, 0)
        at the exact moment backend.detect() is invoked!
        """
        captured_frames: List[Any] = []

        class SpyNeuralBackend(ai.BaseDetectorBackend):
            provider = "mock-neural"
            ready = True
            standby = False

            def detect(self, masked_frame, privacy_mask, camera_id, conf_threshold):
                captured_frames.append(masked_frame.copy())
                return [
                    # Candidate box inside privacy mask -> should be filtered & counted in maskedOutCount
                    {
                        "category": "person",
                        "label": "Person",
                        "confidence": 0.91,
                        "x": 15.0,
                        "y": 15.0,
                        "w": 15.0,
                        "h": 25.0,
                        "inferMs": 2.1,
                        "provider": self.provider,
                    },
                    # Candidate box outside privacy mask -> should survive
                    {
                        "category": "vehicle",
                        "label": "Car",
                        "confidence": 0.95,
                        "x": 65.0,
                        "y": 60.0,
                        "w": 22.0,
                        "h": 20.0,
                        "inferMs": 2.1,
                        "provider": self.provider,
                    },
                ], 2.1

        hw = ai.HostHardwareInfo(arch="x86_64", cpu_cores=4, cpu_model="Test", simd=["avx2"], can_run_local_ai=True)
        engine = ai.LocalAIEngine(hw=hw, env={"SAURON_AI_PROVIDER": "auto"})
        engine.backend = SpyNeuralBackend()

        # Bright red/white image everywhere before masking
        scene = make_synthetic_scene(width=200, height=200, bg=(240, 230, 220))
        jpeg_bytes = make_jpeg_from_array(scene)
        mask_poly = [[[10, 10], [45, 10], [40, 48], [10, 45]]]

        res = engine.detect_image(image_bytes=jpeg_bytes, privacy_masks=mask_poly)

        self.assertEqual(len(captured_frames), 1)
        seen_by_model = captured_frames[0]
        # Pixel inside privacy mask MUST be exact (0, 0, 0) BEFORE inference
        self.assertEqual(tuple(seen_by_model[50, 50].tolist()), (0, 0, 0))
        # Pixel outside privacy mask MUST remain bright (> 200)
        self.assertGreater(int(seen_by_model[150, 150, 0]), 200)

        # Post-filter dropped the masked candidate and kept only the unmasked vehicle
        self.assertEqual(res["maskedOutCount"], 1)
        self.assertTrue(res["privacyMaskApplied"])
        self.assertGreater(res["maskedPixels"], 3000)
        self.assertEqual(len(res["detections"]), 1)
        self.assertEqual(res["detections"][0]["category"], "vehicle")

        # An unmasked request following a masked one should pass both candidates.
        plain = engine.detect_image(image_bytes=jpeg_bytes)
        self.assertFalse(plain["privacyMaskApplied"])
        self.assertEqual(len(plain["detections"]), 2)
        self.assertGreater(int(captured_frames[-1][50, 50, 0]), 200)

    @unittest.skipUnless(HAS_NUMPY and HAS_PIL, "Requires NumPy and Pillow")
    def test_motion_fallback_blind_to_activity_inside_privacy_mask(self) -> None:
        """
        Real motion+contour fallback MUST produce 0 detections when motion occurs ONLY
        inside an irregular privacy polygon, and MUST detect motion outside the mask.
        """
        hw = ai.HostHardwareInfo(arch="x86_64", cpu_cores=4, cpu_model="Test", simd=["avx2"], can_run_local_ai=True)
        engine = ai.LocalAIEngine(hw=hw, env={"SAURON_AI_PROVIDER": "numpy-motion"})
        engine.backend = ai.MotionContourBackend(use_opencv=False)

        # Irregular quadrilateral masking the right half (x: 55..98%, y: 10..92%)
        privacy_masks = [[[55, 10], [98, 12], [96, 92], [58, 88]]]

        # Frame 1: blank static porch baseline
        f1 = make_jpeg_from_array(make_synthetic_scene(width=200, height=200, bg=(110, 110, 110)))
        r1 = engine.detect_image(f1, privacy_masks=privacy_masks, camera_id="porch-test")
        self.assertEqual(r1["detections"], [])

        # Frame 2: bright moving object strictly INSIDE the privacy mask -> MUST be 0 detections!
        f2_masked_only = make_jpeg_from_array(
            make_synthetic_scene(
                width=200,
                height=200,
                bg=(110, 110, 110),
                rects=[(130, 50, 175, 150, (255, 255, 255))],
            )
        )
        r2 = engine.detect_image(f2_masked_only, privacy_masks=privacy_masks, camera_id="porch-test")
        self.assertEqual(r2["detections"], [], f"Expected 0 detections inside mask, got: {r2['detections']}")

        # Frame 3: tall person-shaped bright object OUTSIDE mask (x: 15..30%, y: 25..78%) -> MUST detect!
        f3_outside = make_jpeg_from_array(
            make_synthetic_scene(
                width=200,
                height=200,
                bg=(110, 110, 110),
                rects=[(30, 50, 60, 156, (255, 255, 255))],
            )
        )
        r3 = engine.detect_image(f3_outside, privacy_masks=privacy_masks, camera_id="porch-test")
        self.assertGreaterEqual(len(r3["detections"]), 1)
        det = r3["detections"][0]
        self.assertEqual(det["category"], "person")
        self.assertLess(det["x"], 35.0)
        self.assertEqual(det["provider"], "numpy-motion")

    @unittest.skipUnless(HAS_NUMPY and HAS_PIL, "Requires NumPy and Pillow")
    def test_full_frame_privacy_mask_safe_zero_detections(self) -> None:
        hw = ai.HostHardwareInfo(arch="x86_64", cpu_cores=4, cpu_model="Test", simd=["avx2"], can_run_local_ai=True)
        engine = ai.LocalAIEngine(hw=hw)
        engine.backend = ai.MotionContourBackend(use_opencv=False)
        jpeg = make_jpeg_from_array(
            make_synthetic_scene(200, 200, rects=[(40, 40, 100, 120, (255, 255, 255))])
        )
        res = engine.detect_image(jpeg, privacy_masks=[[[0, 0], [100, 0], [100, 100], [0, 100]]])
        self.assertEqual(res["detections"], [])
        self.assertTrue(res["privacyMaskApplied"])

    def test_detection_zones_and_class_filtering(self) -> None:
        zones = ai.normalize_detection_zones(
            [
                {
                    "name": "Driveway",
                    "enabled": True,
                    "classes": ["vehicle", "person"],
                    "points": "40,40 95,40 95,95 40,95",
                }
            ]
        )
        dets = [
            {"category": "vehicle", "label": "Car", "confidence": 0.9, "x": 55, "y": 55, "w": 20, "h": 20},
            {"category": "pet", "label": "Dog", "confidence": 0.9, "x": 55, "y": 55, "w": 10, "h": 10},
            {"category": "person", "label": "Person", "confidence": 0.9, "x": 5, "y": 5, "w": 10, "h": 20},
        ]
        kept, masked_out, zone_filtered = ai.filter_detections(
            dets, privacy_mask=None, width=100, height=100, detection_zones=zones, requested_classes=None
        )
        self.assertEqual(masked_out, 0)
        self.assertEqual(zone_filtered, 2)
        self.assertEqual(len(kept), 1)
        self.assertEqual(kept[0]["category"], "vehicle")


# ---------------------------------------------------------------------------
# 2. Local Face Embedding & Cosine Similarity Matching Tests
# ---------------------------------------------------------------------------


class TestFaceEmbeddingAndCosineMatching(unittest.TestCase):
    def test_cosine_similarity_and_vault_matching(self) -> None:
        v_maya = ai.l2_normalize([0.9, 0.2, 0.1, 0.4])
        v_alex = ai.l2_normalize([-0.3, 0.8, -0.5, 0.1])
        query_maya = ai.l2_normalize([0.88, 0.23, 0.09, 0.41])

        self.assertAlmostEqual(ai.cosine_similarity(v_maya, v_maya), 1.0, places=5)
        self.assertAlmostEqual(ai.cosine_similarity([1, 0], [0, 1]), 0.0, places=5)
        self.assertAlmostEqual(ai.cosine_similarity([1, 0], [-1, 0]), -1.0, places=5)
        # Edge cases: zero vector & mismatched length never crash or NaN
        self.assertEqual(ai.cosine_similarity([0, 0, 0], [1, 2, 3]), 0.0)
        self.assertEqual(ai.cosine_similarity([1, 2], [1, 2, 3]), 0.0)

        vault = [
            {"id": "p-alex", "name": "Alex", "embedding": v_alex},
            {"id": "p-maya", "name": "Maya", "embedding": v_maya},
        ]
        res = ai.match_face_vault(query_maya, vault, threshold=0.80)
        self.assertTrue(res["match"]["matched"])
        self.assertEqual(res["match"]["personId"], "p-maya")
        self.assertEqual(res["match"]["name"], "Maya")
        self.assertGreater(res["match"]["similarity"], 0.99)

        # Unmatched when query is orthogonal / below threshold
        unknown = ai.l2_normalize([0.0, 0.0, 1.0, 0.0])
        res_unknown = ai.match_face_vault(unknown, vault, threshold=0.70)
        self.assertFalse(res_unknown["match"]["matched"])
        self.assertIsNone(res_unknown["match"]["personId"])

    @unittest.skipUnless(HAS_NUMPY and HAS_PIL, "Requires NumPy and Pillow")
    def test_local_face_embedding_consistency_and_separation(self) -> None:
        face_a_ref = make_synthetic_face_jpeg(seed=1, brightness_shift=0)
        face_a_dim = make_synthetic_face_jpeg(seed=1, brightness_shift=-22)
        face_b = make_synthetic_face_jpeg(seed=2, brightness_shift=0)

        hw = ai.HostHardwareInfo(arch="x86_64", cpu_cores=4, cpu_model="Test", simd=["avx2"], can_run_local_ai=True)
        engine = ai.LocalAIEngine(hw=hw)

        emb_a = engine.embed_face_image(face_a_ref)
        self.assertTrue(emb_a["ok"])
        self.assertEqual(emb_a["dimensions"], 128)
        self.assertTrue(emb_a["normalized"])
        norm = math.sqrt(sum(v * v for v in emb_a["embedding"]))
        self.assertAlmostEqual(norm, 1.0, places=4)

        emb_b = engine.embed_face_image(face_b)
        vault = [
            {"id": "person-a", "name": "Maya", "embedding": emb_a["embedding"]},
            {"id": "person-b", "name": "Courier", "embedding": emb_b["embedding"]},
        ]

        # Brightness-shifted crop of Person A must match Person A with high cosine similarity!
        matched_a = engine.embed_face_image(face_a_dim, vault=vault, threshold=0.70)
        self.assertTrue(matched_a["match"]["matched"])
        self.assertEqual(matched_a["match"]["personId"], "person-a")
        self.assertEqual(matched_a["match"]["name"], "Maya")
        self.assertGreater(matched_a["match"]["similarity"], 0.90)

        # Cross-identity similarity must be substantially lower than same-identity similarity
        sim_same = ai.cosine_similarity(emb_a["embedding"], matched_a["embedding"])
        sim_diff = ai.cosine_similarity(emb_a["embedding"], emb_b["embedding"])
        self.assertGreater(sim_same - sim_diff, 0.25)


# ---------------------------------------------------------------------------
# 3. Dynamic Hardware Probing & Accelerator Provider Fallback Tests
# ---------------------------------------------------------------------------


class TestDynamicProviderSelectionAndHardwareGate(unittest.TestCase):
    def test_low_power_non_avx2_nas_enters_clean_standby(self) -> None:
        """Low-power pre-AVX2 Celeron NAS without GPU/TPU MUST enter standby cleanly (zero crash)."""
        with tempfile.TemporaryDirectory() as tmp:
            cpuinfo = Path(tmp) / "cpuinfo"
            cpuinfo.write_text(
                "processor\t: 0\nmodel name\t: Intel(R) Celeron(R) J3455 CPU @ 1.50GHz\n"
                "flags\t\t: fpu vme de pse tsc msr pae sse sse2 ssse3 sse4_1 sse4_2\n",
                encoding="utf-8",
            )
            empty_dev = Path(tmp) / "dev"
            empty_dev.mkdir()

            hw = ai.probe_host_hardware(
                env={},
                proc_cpuinfo_path=str(cpuinfo),
                dev_dir=str(empty_dev),
                sys_usb_dir=str(Path(tmp) / "usb"),
                platform_system="Linux",
                platform_machine="x86_64",
                cpu_count=4,
                which_fn=lambda _cmd: None,
                lib_probe=lambda _lib: False,
            )
            self.assertFalse(hw.can_run_local_ai)
            self.assertEqual(hw.cpu_model, "Intel(R) Celeron(R) J3455 CPU @ 1.50GHz")
            self.assertEqual(hw.accelerators(), [])

            engine = ai.LocalAIEngine(models_dir=tmp, hw=hw, env={})
            h = engine.health()
            self.assertTrue(h["ok"])
            self.assertEqual(h["provider"], "standby")
            self.assertFalse(h["ready"])
            self.assertTrue(h["standby"])
            self.assertEqual(h["modelsLoaded"], [])

            # /detect in standby never crashes even with empty bytes
            det_res = engine.detect_image(b"", privacy_masks=[[[0, 0], [10, 0], [10, 10]]])
            self.assertEqual(det_res["detections"], [])
            self.assertTrue(det_res["standby"])

    def test_low_power_nas_stays_standby_unless_coral_or_rocm_added(self) -> None:
        """
        Low-power pre-AVX2 NAS (even with /dev/dri/renderD128 present): VAAPI is unsupported,
        so it stays in standby; adding a USB Coral TPU or AMD ROCm (/dev/kfd) enables local AI!
        """
        with tempfile.TemporaryDirectory() as tmp:
            cpuinfo = Path(tmp) / "cpuinfo"
            cpuinfo.write_text(
                "processor\t: 0\nmodel name\t: Low-Power Quad-Core NAS CPU @ 1.60GHz\n"
                "flags\t\t: fpu vme de pse tsc msr pae aes sse4_1 sse4_2\n",
                encoding="utf-8",
            )
            dev_dir = Path(tmp) / "dev"
            (dev_dir / "dri").mkdir(parents=True)
            (dev_dir / "dri" / "renderD128").write_text("", encoding="utf-8")
            usb_dir = Path(tmp) / "usb"
            usb_dir.mkdir()

            hw_nas = ai.probe_host_hardware(
                env={},
                proc_cpuinfo_path=str(cpuinfo),
                dev_dir=str(dev_dir),
                sys_usb_dir=str(usb_dir),
                platform_system="Linux",
                platform_machine="x86_64",
                cpu_count=4,
                which_fn=lambda _cmd: None,
                lib_probe=lambda _lib: False,
            )
            self.assertFalse(hw_nas.can_run_local_ai)
            self.assertFalse(hw_nas.has_amd_gpu)
            self.assertEqual(ai.LocalAIEngine(models_dir=tmp, hw=hw_nas, env={}).health()["provider"], "standby")

            # Adding AMD Radeon ROCm (/dev/kfd) enables local AI
            (dev_dir / "kfd").write_text("", encoding="utf-8")
            hw_rocm = ai.probe_host_hardware(
                env={},
                proc_cpuinfo_path=str(cpuinfo),
                dev_dir=str(dev_dir),
                sys_usb_dir=str(usb_dir),
                platform_system="Linux",
                platform_machine="x86_64",
                cpu_count=4,
                which_fn=lambda _cmd: None,
                lib_probe=lambda _lib: False,
            )
            self.assertTrue(hw_rocm.has_amd_gpu)
            self.assertTrue(hw_rocm.can_run_local_ai)
            self.assertIn("amd-rocm", hw_rocm.accelerators())
            (dev_dir / "kfd").unlink()

            # Plugging a USB Google Coral Edge TPU (18d1:9302) dynamically enables local AI
            coral_usb = usb_dir / "1-1"
            coral_usb.mkdir()
            (coral_usb / "idVendor").write_text("18d1\n", encoding="utf-8")
            (coral_usb / "idProduct").write_text("9302\n", encoding="utf-8")

            hw_nas_coral = ai.probe_host_hardware(
                env={},
                proc_cpuinfo_path=str(cpuinfo),
                dev_dir=str(dev_dir),
                sys_usb_dir=str(usb_dir),
                platform_system="Linux",
                platform_machine="x86_64",
                cpu_count=4,
                which_fn=lambda _cmd: None,
                lib_probe=lambda _lib: False,
            )
            self.assertEqual(hw_nas_coral.coral_devices, ["usb:0"])
            self.assertTrue(hw_nas_coral.can_run_local_ai)
            self.assertIn("coral-edgetpu", hw_nas_coral.accelerators())

            # SAURON_AI_ENABLE=0 explicitly disables AI even on Coral-equipped hosts
            hw_disabled = ai.probe_host_hardware(
                env={"SAURON_AI_ENABLE": "0"},
                proc_cpuinfo_path=str(cpuinfo),
                dev_dir=str(dev_dir),
                sys_usb_dir=str(usb_dir),
                platform_system="Linux",
                platform_machine="x86_64",
                cpu_count=4,
                which_fn=lambda _cmd: None,
                lib_probe=lambda _lib: False,
            )
            self.assertFalse(hw_disabled.can_run_local_ai)

    def test_provider_priority_ladder(self) -> None:
        """Verify strict priority: Coral -> TensorRT -> CUDA -> AMD ROCm -> OpenVINO -> CPU ONNX -> OpenCV -> NumPy -> Standby."""
        hw_all = ai.HostHardwareInfo(
            arch="x86_64",
            cpu_cores=8,
            cpu_model="Server CPU",
            simd=["avx2"],
            coral_devices=["pci:0", "pci:1"],
            has_nvidia=True,
            has_amd_gpu=True,
            can_run_local_ai=True,
        )

        # 1. Coral beats everything when Coral device + LiteRT + model present
        sel, avail = ai.select_best_provider_plan(
            hw=hw_all,
            has_litert=True,
            has_coral_models=True,
            ort_providers=["TensorrtExecutionProvider", "CUDAExecutionProvider", "ROCMExecutionProvider", "OpenVINOExecutionProvider", "CPUExecutionProvider"],
            has_onnx_models=True,
            has_opencv=True,
            has_numpy=True,
        )
        self.assertEqual(sel, "coral-edgetpu")
        self.assertEqual(
            avail,
            ["coral-edgetpu", "nvidia-tensorrt", "nvidia-cuda", "amd-rocm", "intel-openvino", "cpu-onnx", "opencv-motion", "numpy-motion"],
        )

        # 2. Without Coral -> NVIDIA TensorRT
        sel, _ = ai.select_best_provider_plan(
            hw=hw_all,
            has_litert=False,
            has_coral_models=False,
            ort_providers=["TensorrtExecutionProvider", "CUDAExecutionProvider", "ROCMExecutionProvider", "CPUExecutionProvider"],
            has_onnx_models=True,
            has_opencv=True,
            has_numpy=True,
        )
        self.assertEqual(sel, "nvidia-tensorrt")

        # 3. Without TensorRT -> NVIDIA CUDA
        sel, _ = ai.select_best_provider_plan(
            hw=hw_all,
            has_litert=False,
            has_coral_models=False,
            ort_providers=["CUDAExecutionProvider", "ROCMExecutionProvider", "CPUExecutionProvider"],
            has_onnx_models=True,
            has_opencv=True,
            has_numpy=True,
        )
        self.assertEqual(sel, "nvidia-cuda")

        # 4. AMD Radeon ROCm host
        hw_amd = ai.HostHardwareInfo(arch="x86_64", cpu_cores=8, cpu_model="Ryzen", simd=["avx2"], has_amd_gpu=True, can_run_local_ai=True)
        sel, _ = ai.select_best_provider_plan(
            hw=hw_amd,
            has_litert=False,
            has_coral_models=False,
            ort_providers=["ROCMExecutionProvider", "CPUExecutionProvider"],
            has_onnx_models=True,
            has_opencv=True,
            has_numpy=True,
        )
        self.assertEqual(sel, "amd-rocm")

        # 5. Pure CPU ONNX INT8
        hw_cpu = ai.HostHardwareInfo(arch="x86_64", cpu_cores=8, cpu_model="Ryzen", simd=["avx2"], can_run_local_ai=True)
        sel, _ = ai.select_best_provider_plan(
            hw=hw_cpu,
            has_litert=False,
            has_coral_models=False,
            ort_providers=["CPUExecutionProvider"],
            has_onnx_models=True,
            has_opencv=True,
            has_numpy=True,
        )
        self.assertEqual(sel, "cpu-onnx")

        # 6. No ML wheels/models on constrained NAS -> OpenCV motion -> NumPy motion -> Standby
        sel, _ = ai.select_best_provider_plan(
            hw=hw_cpu, has_litert=False, has_coral_models=False, ort_providers=[], has_onnx_models=False, has_opencv=True, has_numpy=True
        )
        self.assertEqual(sel, "opencv-motion")

        sel, _ = ai.select_best_provider_plan(
            hw=hw_cpu, has_litert=False, has_coral_models=False, ort_providers=[], has_onnx_models=False, has_opencv=False, has_numpy=True
        )
        self.assertEqual(sel, "numpy-motion")

        sel, _ = ai.select_best_provider_plan(
            hw=hw_cpu, has_litert=False, has_coral_models=False, ort_providers=[], has_onnx_models=False, has_opencv=False, has_numpy=False
        )
        self.assertEqual(sel, "standby")

    @unittest.skipUnless(HAS_NUMPY and HAS_PIL, "Requires NumPy and Pillow")
    def test_coral_edgetpu_mock_and_graceful_delegate_failure_fallback(self) -> None:
        """
        Test real CoralEdgeTPUBackend wiring with mocked ai_edge_litert (YOLO26n E2E output)
        AND test graceful fallback to CPU ONNX when libedgetpu delegate throws OSError!
        """
        with tempfile.TemporaryDirectory() as tmp:
            models = Path(tmp)
            (models / "yolo26n_int8_edgetpu.tflite").write_bytes(b"TFL3-MOCK")
            (models / "yolo26n_int8.onnx").write_bytes(b"ONNX-MOCK")

            delegates_requested: List[Tuple[str, Any]] = []

            class FakeInterpreter:
                def __init__(self, model_path: str, experimental_delegates=None):
                    self.model_path = model_path
                    self.delegates = experimental_delegates

                def allocate_tensors(self):
                    pass

                def get_input_details(self):
                    return [{"index": 0, "shape": [1, 320, 320, 3], "dtype": ai.np.uint8, "quantization": (0.0, 0)}]

                def get_output_details(self):
                    return [{"index": 1, "shape": [1, 2, 6], "dtype": ai.np.float32, "quantization": (0.0, 0)}]

                def set_tensor(self, idx, val):
                    self._last_input = val

                def invoke(self):
                    pass

                def get_tensor(self, idx):
                    # YOLO26n E2E output: [x1, y1, x2, y2, score, class_id]
                    return ai.np.array(
                        [[[32.0, 64.0, 128.0, 256.0, 0.94, 0.0], [160.0, 160.0, 288.0, 256.0, 0.89, 2.0]]],
                        dtype=ai.np.float32,
                    )

            def fake_load_delegate(lib: str, options=None):
                delegates_requested.append((lib, options))
                return {"lib": lib, "options": options}

            fake_litert = types.SimpleNamespace(Interpreter=FakeInterpreter, load_delegate=fake_load_delegate)

            class FakeSessionOptions:
                intra_op_num_threads = 1
                inter_op_num_threads = 1
                graph_optimization_level = 0

            class FakeOrtSession:
                def __init__(self, path, sess_options=None, providers=None):
                    self.providers = providers

                def get_inputs(self):
                    return [types.SimpleNamespace(name="images", shape=[1, 3, 640, 640])]

                def run(self, _out, _feed):
                    return [ai.np.array([[[64.0, 64.0, 320.0, 320.0, 0.88, 16.0]]], dtype=ai.np.float32)]

            fake_ort = types.SimpleNamespace(
                get_available_providers=lambda: ["CPUExecutionProvider"],
                SessionOptions=FakeSessionOptions,
                InferenceSession=FakeOrtSession,
            )

            hw_coral = ai.HostHardwareInfo(
                arch="x86_64",
                cpu_cores=8,
                cpu_model="Test",
                simd=["avx2"],
                coral_devices=["pci:0", "pci:1"],
                can_run_local_ai=True,
            )

            def mock_import_ok(name: str):
                if name == "ai_edge_litert.interpreter":
                    return fake_litert
                if name == "onnxruntime":
                    return fake_ort
                raise ImportError(name)

            engine = ai.LocalAIEngine(models_dir=str(models), hw=hw_coral, env={}, import_fn=mock_import_ok)
            self.assertEqual(engine.health()["provider"], "coral-edgetpu")
            self.assertEqual(engine.health()["modelsLoaded"], ["yolo26n_int8_edgetpu"])
            self.assertEqual(delegates_requested[0][1], {"device": "pci:0"})

            jpeg = make_jpeg_from_array(make_synthetic_scene(160, 160))
            det = engine.detect_image(jpeg)
            self.assertEqual(len(det["detections"]), 2)
            self.assertEqual(det["detections"][0]["category"], "person")
            self.assertEqual(det["detections"][1]["category"], "vehicle")
            self.assertEqual(det["detections"][1]["label"], "Car")

            # Now simulate Coral libedgetpu delegate load failure -> MUST cleanly fall back to cpu-onnx!
            def broken_delegate(_lib, _opts=None):
                raise OSError("libedgetpu.so.1 not found")

            broken_litert = types.SimpleNamespace(Interpreter=FakeInterpreter, load_delegate=broken_delegate)

            def mock_import_broken_coral(name: str):
                if name == "ai_edge_litert.interpreter":
                    return broken_litert
                if name == "onnxruntime":
                    return fake_ort
                raise ImportError(name)

            fallback_engine = ai.LocalAIEngine(
                models_dir=str(models), hw=hw_coral, env={}, import_fn=mock_import_broken_coral
            )
            self.assertEqual(fallback_engine.health()["provider"], "cpu-onnx")
            det_fb = fallback_engine.detect_image(jpeg)
            self.assertEqual(det_fb["detections"][0]["category"], "pet")
            self.assertEqual(det_fb["detections"][0]["label"], "Dog")

    @unittest.skipUnless(HAS_NUMPY and HAS_PIL, "Requires NumPy and Pillow")
    def test_dual_coral_face_embed_and_onnx_tensorrt_provider_selection(self) -> None:
        """Verify Dual-TPU pci:1 face embedding (GhostFaceNet) and NVIDIA TensorRT AdaFace embedding."""
        with tempfile.TemporaryDirectory() as tmp:
            models = Path(tmp)
            (models / "yolo26n_int8_edgetpu.tflite").write_bytes(b"TFL3")
            (models / "ghostfacenet_int8_edgetpu.tflite").write_bytes(b"TFL3-FACE")
            (models / "yolo26l.onnx").write_bytes(b"ONNX")
            (models / "adaface.onnx").write_bytes(b"ONNX-FACE")

            pinned_devices: List[Any] = []

            class FakeDualInterpreter:
                def __init__(self, model_path: str, experimental_delegates=None):
                    self.is_embed = "ghostfacenet" in model_path

                def allocate_tensors(self):
                    pass

                def get_input_details(self):
                    sz = 112 if self.is_embed else 320
                    return [{"index": 0, "shape": [1, sz, sz, 3], "dtype": ai.np.uint8, "quantization": (0.0, 0)}]

                def get_output_details(self):
                    if self.is_embed:
                        return [{"index": 1, "shape": [1, 4], "dtype": ai.np.float32, "quantization": (0.0, 0)}]
                    return [
                        {"index": 1, "shape": [1, 1, 4], "dtype": ai.np.float32, "quantization": (0.0, 0)},
                        {"index": 2, "shape": [1, 1], "dtype": ai.np.float32, "quantization": (0.0, 0)},
                        {"index": 3, "shape": [1, 1], "dtype": ai.np.float32, "quantization": (0.0, 0)},
                        {"index": 4, "shape": [1], "dtype": ai.np.float32, "quantization": (0.0, 0)},
                    ]

                def set_tensor(self, idx, val):
                    pass

                def invoke(self):
                    pass

                def get_tensor(self, idx):
                    if self.is_embed:
                        return ai.np.array([[3.0, 4.0, 0.0, 0.0]], dtype=ai.np.float32)
                    if idx == 1:
                        return ai.np.array([[[0.2, 0.1, 0.8, 0.4]]], dtype=ai.np.float32)
                    if idx == 2:
                        return ai.np.array([[28.0]], dtype=ai.np.float32)  # package
                    if idx == 3:
                        return ai.np.array([[0.93]], dtype=ai.np.float32)
                    return ai.np.array([1.0], dtype=ai.np.float32)

            def track_delegate(lib: str, options=None):
                pinned_devices.append(options)
                return {"lib": lib, "options": options}

            fake_litert = types.SimpleNamespace(Interpreter=FakeDualInterpreter, load_delegate=track_delegate)
            hw_dual = ai.HostHardwareInfo(
                arch="x86_64",
                cpu_cores=8,
                cpu_model="Xeon",
                simd=["avx2"],
                coral_devices=["pci:0", "pci:1"],
                can_run_local_ai=True,
            )
            coral_eng = ai.LocalAIEngine(
                models_dir=str(models),
                hw=hw_dual,
                env={},
                import_fn=lambda n: fake_litert if n == "ai_edge_litert.interpreter" else (_ for _ in ()).throw(ImportError(n)),
            )
            self.assertEqual(pinned_devices, [{"device": "pci:0"}, {"device": "pci:1"}])
            self.assertEqual(coral_eng.health()["modelsLoaded"], ["yolo26n_int8_edgetpu", "ghostfacenet_int8_edgetpu"])

            face_jpg = make_synthetic_face_jpeg(seed=1)
            det_ssd = coral_eng.detect_image(face_jpg)
            self.assertEqual(det_ssd["detections"][0]["category"], "package")
            emb_coral = coral_eng.embed_face_image(face_jpg)
            self.assertEqual(emb_coral["model"], "ghostfacenet_int8_edgetpu")
            self.assertEqual(emb_coral["embedding"], [0.6, 0.8, 0.0, 0.0])

            # Test NVIDIA TensorRT provider selection + AdaFace ONNX embedding
            class FakeOpts:
                intra_op_num_threads = 1
                inter_op_num_threads = 1
                graph_optimization_level = 0

            class FakeTrtSession:
                def __init__(self, path, sess_options=None, providers=None):
                    self.is_face = "adaface" in path
                    self.providers = providers

                def get_inputs(self):
                    sz = 112 if self.is_face else 640
                    return [types.SimpleNamespace(name="input", shape=[1, 3, sz, sz])]

                def run(self, _out, _feed):
                    if self.is_face:
                        return [ai.np.array([[0.0, 0.0, 6.0, 8.0]], dtype=ai.np.float32)]
                    return [ai.np.array([[[64.0, 64.0, 256.0, 384.0, 0.96, 0.0]]], dtype=ai.np.float32)]

            fake_ort = types.SimpleNamespace(
                get_available_providers=lambda: ["TensorrtExecutionProvider", "CUDAExecutionProvider", "CPUExecutionProvider"],
                SessionOptions=FakeOpts,
                InferenceSession=FakeTrtSession,
            )
            hw_gpu = ai.HostHardwareInfo(
                arch="x86_64", cpu_cores=8, cpu_model="Xeon", simd=["avx2"], has_nvidia=True, can_run_local_ai=True
            )
            gpu_eng = ai.LocalAIEngine(
                models_dir=str(models),
                hw=hw_gpu,
                env={},
                import_fn=lambda n: fake_ort if n == "onnxruntime" else (_ for _ in ()).throw(ImportError(n)),
            )
            self.assertEqual(gpu_eng.health()["provider"], "nvidia-tensorrt")
            self.assertEqual(gpu_eng.health()["modelsLoaded"], ["yolo26l", "adaface"])
            emb_gpu = gpu_eng.embed_face_image(face_jpg)
            self.assertEqual(emb_gpu["model"], "adaface")
            self.assertEqual(emb_gpu["embedding"], [0.0, 0.0, 0.6, 0.8])


# ---------------------------------------------------------------------------
# 4. Live HTTP Micro-Worker Endpoint Tests (127.0.0.1:<port>)
# ---------------------------------------------------------------------------


class TestHTTPEndpoints(unittest.TestCase):
    def setUp(self) -> None:
        hw = ai.HostHardwareInfo(
            arch="x86_64",
            cpu_cores=4,
            cpu_model="Test AVX2 CPU",
            simd=["avx2", "sse4_2"],
            can_run_local_ai=True,
        )
        self.engine = ai.LocalAIEngine(models_dir="__nonexistent_dir__", hw=hw, env={})
        self.server, _ = ai.create_server(host="127.0.0.1", port=0, engine=self.engine)
        self.port = self.server.server_address[1]
        self.base_url = f"http://127.0.0.1:{self.port}"
        self.thread = threading.Thread(target=self.server.serve_forever, kwargs={"poll_interval": 0.05}, daemon=True)
        self.thread.start()

    def tearDown(self) -> None:
        self.server.shutdown()
        self.server.server_close()
        self.thread.join(timeout=2.0)

    def test_health_endpoint_contract(self) -> None:
        status, body = http_request(f"{self.base_url}/health")
        self.assertEqual(status, 200)
        self.assertTrue(body["ok"])
        self.assertIn("provider", body)
        self.assertIsInstance(body["modelsLoaded"], list)
        self.assertIn("ready", body)
        self.assertTrue(body["hardware"]["canRunLocalAi"])

    @unittest.skipUnless(HAS_NUMPY and HAS_PIL, "Requires NumPy and Pillow")
    def test_detect_raw_jpeg_and_headers_with_privacy_mask(self) -> None:
        # Bright tall person box on left (unmasked), bright box on right (masked!)
        scene = make_synthetic_scene(
            width=200,
            height=200,
            bg=(110, 110, 110),
            rects=[
                (25, 45, 55, 160, (250, 250, 250)),
                (140, 40, 185, 150, (250, 250, 250)),
            ],
        )
        jpeg = make_jpeg_from_array(scene)
        cfg = {
            "privacy_masks": [[[60, 10], [98, 10], [98, 90], [60, 90]]],
            "detection_zones": [[[0, 0], [58, 0], [58, 100], [0, 100]]],
            "classes": ["person", "vehicle", "package", "pet", "face"],
        }
        status, body = http_request(
            f"{self.base_url}/detect",
            method="POST",
            data=jpeg,
            headers={
                "Content-Type": "image/jpeg",
                "X-Sauron-Config": json.dumps(cfg),
            },
        )
        self.assertEqual(status, 200)
        self.assertIn("detections", body)
        self.assertIn("maskedOutCount", body)
        self.assertTrue(body["privacyMaskApplied"])
        self.assertGreaterEqual(len(body["detections"]), 1)
        for det in body["detections"]:
            for key in ("category", "label", "confidence", "x", "y", "w", "h", "inferMs", "provider"):
                self.assertIn(key, det)
            # Every returned detection MUST be strictly outside the right-side privacy mask (x < 60%)
            self.assertLess(det["x"], 60.0)

    @unittest.skipUnless(HAS_NUMPY and HAS_PIL, "Requires NumPy and Pillow")
    def test_detect_multipart_form_data_python313_safe(self) -> None:
        scene = make_synthetic_scene(
            width=200,
            height=200,
            bg=(100, 100, 100),
            rects=[(30, 50, 60, 160, (255, 255, 255))],
        )
        jpeg = make_jpeg_from_array(scene)
        ctype, payload = build_multipart(
            boundary="----SauronBoundary777",
            files={"image": ("frame.jpg", "image/jpeg", jpeg)},
            fields={
                "privacy_masks": json.dumps([[[70, 0], [100, 0], [100, 100], [70, 100]]]),
                "classes": json.dumps(["person", "vehicle"]),
            },
        )
        status, body = http_request(
            f"{self.base_url}/detect",
            method="POST",
            data=payload,
            headers={"Content-Type": ctype},
        )
        self.assertEqual(status, 200)
        self.assertTrue(body["privacyMaskApplied"])
        self.assertGreaterEqual(len(body["detections"]), 1)

        # Also verify JSON base64 payload support
        st_j, body_j = http_request(
            f"{self.base_url}/detect",
            method="POST",
            data=json.dumps(
                {
                    "image_b64": base64.b64encode(jpeg).decode("ascii"),
                    "privacy_masks": [[[70, 0], [100, 0], [100, 100], [70, 100]]],
                    "classes": ["person", "vehicle"],
                }
            ).encode("utf-8"),
            headers={"Content-Type": "application/json"},
        )
        self.assertEqual(st_j, 200)
        self.assertTrue(body_j["privacyMaskApplied"])
        self.assertGreaterEqual(len(body_j["detections"]), 1)

    @unittest.skipUnless(HAS_NUMPY and HAS_PIL, "Requires NumPy and Pillow")
    def test_embed_face_and_match_face_endpoints(self) -> None:
        face_maya = make_synthetic_face_jpeg(seed=1, brightness_shift=0)
        face_maya_2 = make_synthetic_face_jpeg(seed=1, brightness_shift=18)
        face_other = make_synthetic_face_jpeg(seed=2, brightness_shift=0)

        # Enroll Maya via raw JPEG POST /embed-face
        st1, enroll = http_request(
            f"{self.base_url}/embed-face",
            method="POST",
            data=face_maya,
            headers={"Content-Type": "image/jpeg"},
        )
        self.assertEqual(st1, 200)
        self.assertTrue(enroll["ok"])
        self.assertEqual(enroll["dimensions"], 128)
        self.assertTrue(enroll["normalized"])

        # Enroll Other via JSON base64 POST /embed-face
        st2, enroll_other = http_request(
            f"{self.base_url}/embed-face",
            method="POST",
            data=json.dumps({"image_b64": base64.b64encode(face_other).decode("ascii")}).encode("utf-8"),
            headers={"Content-Type": "application/json"},
        )
        self.assertEqual(st2, 200)

        vault = [
            {"id": "vault-maya", "name": "Maya", "embedding": enroll["embedding"]},
            {"id": "vault-other", "name": "Other", "embedding": enroll_other["embedding"]},
        ]

        # Query second capture of Maya against local Face Vault via header
        st3, query = http_request(
            f"{self.base_url}/embed-face",
            method="POST",
            data=face_maya_2,
            headers={
                "Content-Type": "image/jpeg",
                "X-Face-Vault": json.dumps(vault),
                "X-Match-Threshold": "0.70",
            },
        )
        self.assertEqual(st3, 200)
        self.assertTrue(query["match"]["matched"])
        self.assertEqual(query["match"]["personId"], "vault-maya")
        self.assertGreater(query["match"]["similarity"], 0.90)

        # Direct vector match via POST /match-face
        st4, mres = http_request(
            f"{self.base_url}/match-face",
            method="POST",
            data=json.dumps({"embedding": query["embedding"], "vault": vault, "threshold": 0.70}).encode("utf-8"),
            headers={"Content-Type": "application/json"},
        )
        self.assertEqual(st4, 200)
        self.assertTrue(mres["match"]["matched"])
        self.assertEqual(mres["match"]["name"], "Maya")

    def test_error_handling_and_standby_http(self) -> None:
        # Corrupt JPEG -> clean HTTP 400
        st_bad, err_bad = http_request(
            f"{self.base_url}/detect",
            method="POST",
            data=b"not-a-valid-jpeg-at-all",
            headers={"Content-Type": "image/jpeg"},
        )
        if not self.engine.backend.standby:
            self.assertEqual(st_bad, 400)
            self.assertFalse(err_bad["ok"])

        # Unknown endpoint -> clean HTTP 404
        st_404, err_404 = http_request(f"{self.base_url}/does-not-exist")
        self.assertEqual(st_404, 404)
        self.assertFalse(err_404["ok"])

        # Standby mode HTTP server test
        low_hw = ai.HostHardwareInfo(arch="x86_64", cpu_cores=2, cpu_model="Celeron", simd=["sse4_2"], can_run_local_ai=False)
        standby_engine = ai.LocalAIEngine(hw=low_hw, env={})
        srv, _ = ai.create_server(host="127.0.0.1", port=0, engine=standby_engine)
        port = srv.server_address[1]
        t = threading.Thread(target=srv.serve_forever, kwargs={"poll_interval": 0.05}, daemon=True)
        t.start()
        try:
            st_h, h_body = http_request(f"http://127.0.0.1:{port}/health")
            self.assertEqual(st_h, 200)
            self.assertTrue(h_body["ok"])
            self.assertEqual(h_body["provider"], "standby")
            self.assertFalse(h_body["ready"])

            st_d, d_body = http_request(
                f"http://127.0.0.1:{port}/detect",
                method="POST",
                data=make_ppm_bytes(16, 16),
                headers={"Content-Type": "application/octet-stream"},
            )
            self.assertEqual(st_d, 200)
            self.assertEqual(d_body["detections"], [])
            self.assertEqual(d_body["maskedOutCount"], 0)

            # Standby mode MUST gate /embed-face with 503
            st_e, e_body = http_request(
                f"http://127.0.0.1:{port}/embed-face",
                method="POST",
                data=make_ppm_bytes(16, 16),
                headers={"Content-Type": "application/octet-stream"},
            )
            self.assertEqual(st_e, 503)
            self.assertTrue(e_body.get("standby"))
        finally:
            srv.shutdown()
            srv.server_close()
            t.join(timeout=2.0)

        # Invalid numeric types / NaN / Inf MUST return HTTP 400 (never 500 or non-standard NaN JSON)
        for bad_body in (
            json.dumps({"embedding": [1.0, 0.0], "threshold": []}).encode("utf-8"),
            b'{"embedding":[1.0,0.0],"threshold":"NaN"}',
            b'{"embedding":[1.0,"Infinity"],"threshold":0.5}',
        ):
            st_bad_num, body_bad_num = http_request(
                f"{self.base_url}/match-face",
                method="POST",
                data=bad_body,
                headers={"Content-Type": "application/json"},
            )
            self.assertEqual(st_bad_num, 400)
            self.assertFalse(body_bad_num["ok"])

        # Zero threshold must NOT be overwritten by default 0.55
        st_zero, zero_body = http_request(
            f"{self.base_url}/match-face",
            method="POST",
            data=json.dumps({"embedding": [1.0, 0.0], "vault": [{"id": "p1", "name": "A", "embedding": [0.0, 1.0]}], "threshold": 0.0}).encode("utf-8"),
            headers={"Content-Type": "application/json"},
        )
        self.assertEqual(st_zero, 200)
        self.assertEqual(zero_body["match"]["threshold"], 0.0)
        self.assertTrue(zero_body["match"]["matched"])

        # SimpleRGBImage rejects zero/negative dimensions
        with self.assertRaises(ValueError):
            ai.SimpleRGBImage(0, 0, bytearray())

        # Decompression bomb guard: oversized P6 PPM (>8192px) rejected before allocation
        with self.assertRaises(ValueError):
            ai.decode_image_bytes(b"P6\n10000 10000\n255\n\x00\x00\x00")

        # Multipart Content-Type CRLF header injection is stripped cleanly
        img_out, cfg_out = ai._extract_image_and_config(
            {"Content-Type": "multipart/form-data; boundary=xyz; charset=utf-8\r\nX-Evil: 1"},
            {},
            b"--xyz\r\nContent-Disposition: form-data; name=\"camera_id\"\r\n\r\ncam1\r\n--xyz--\r\n",
        )
        self.assertIsNone(img_out)
        self.assertEqual(cfg_out.get("camera_id"), "cam1")


if __name__ == "__main__":
    unittest.main(verbosity=2)
