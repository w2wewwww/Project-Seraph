using System;
using System.Diagnostics;
using Lily;
using UnityEngine;
using UnityEngine.UI;

namespace Seraph.ShopFix
{
    // Keeps the native hierarchy, controllers, bindings and In/Out completion callbacks intact.
    internal sealed class NativeSubscriptionDialogPresentation
    {
        private readonly Action<string> _log;
        private readonly DialogCloseGate _close = new DialogCloseGate();
        private UISubscriptionPlanDialog _dialog;
        private IntPtr _shownEntity;
        private bool _shown;
        private bool _opening;
        private bool _needsInitialIn;
        private double _openedAt;
        private double _closedAt;
        private Canvas _hostCanvas;
        private CanvasScaler _hostScaler;
        private Transform _nativeUiPlane;
        private Camera _nativeUiCamera;
        private Canvas _sourceCanvas;
        private CanvasScaler _sourceScaler;
        private int _screenWidth;
        private int _screenHeight;

        internal GameObject Root { get; private set; }
        internal bool IsHidden => !_shown && !_close.IsClosing;
        private static double Now => (double)Stopwatch.GetTimestamp() / Stopwatch.Frequency;

        internal NativeSubscriptionDialogPresentation(Action<string> log) => _log = log;

        internal void Prepare(UISubscriptionPlanDialog dialog)
        {
            if (dialog == null || dialog.gameObject == null) return;
            if (_dialog != null && _dialog.Pointer == dialog.Pointer && Root != null) return;

            if (Root == null)
            {
                Root = new GameObject("SubDialogRoot");
                UnityEngine.Object.DontDestroyOnLoad(Root);
                _hostCanvas = Root.AddComponent<Canvas>();
                _hostCanvas.renderMode = RenderMode.ScreenSpaceOverlay;
                _hostCanvas.sortingOrder = 30001;
                Root.AddComponent<GraphicRaycaster>();
                _hostScaler = Root.AddComponent<CanvasScaler>();
                Root.SetActive(false);
            }

            ResolveNativeScaleSource(dialog);
            if (!RefreshHostScale(true))
            {
                _log("native UI scale not ready: plane=" + _nativeUiPlane?.name + " camera=" + _nativeUiCamera?.name
                    + " canvas=" + _sourceCanvas?.name + "; awaiting the game's view camera/scaler");
                return;
            }

            var nativeCanvas = dialog.GetComponent<Canvas>();
            _log("source dialog=" + dialog.Pointer + " parent=" + dialog.transform.parent?.name
                + " canvasMode=" + nativeCanvas?.renderMode + " sorting=" + nativeCanvas?.sortingOrder
                + " override=" + nativeCanvas?.overrideSorting + " localScale=" + dialog.transform.localScale);

            // Only the display host changes. Native animation paths and cached Canvas references survive.
            dialog.transform.SetParent(Root.transform, false);
            var canvases = dialog.GetComponentsInChildren<Canvas>(true);
            foreach (var canvas in canvases)
            {
                if (canvas == null) continue;
                canvas.renderMode = RenderMode.ScreenSpaceOverlay;
                canvas.overrideSorting = false;
            }
            var animators = dialog.GetComponentsInChildren<Animator>(true);
            foreach (var animator in animators)
                if (animator != null && animator.runtimeAnimatorController != null && !animator.enabled)
                    animator.enabled = true;
            if (!dialog.enabled) dialog.enabled = true;

            _dialog = dialog;
            _shownEntity = IntPtr.Zero;
            _shown = false;
            _opening = false;
            _needsInitialIn = true;
            _close.Open();
            Root.SetActive(true);
            _log("prepared native hierarchy: canvases=" + canvases.Length + " animators=" + animators.Length);
        }

        internal void Show(UISubscriptionPlanDialog dialog, IntPtr entity)
        {
            Prepare(dialog);
            if (_dialog == null || _dialog.Pointer != dialog.Pointer || Root == null || entity == IntPtr.Zero) return;
            if (_shown && !_close.IsClosing && _shownEntity == entity) return;

            RefreshHostScale(true);
            bool wasHidden = !Root.activeSelf || _close.IsClosing;
            Root.SetActive(true);
            _close.Open();
            _shownEntity = entity;
            _shown = true;
            _openedAt = Now;

            if (!_dialog.isIn)
                _dialog.In();
            else if ((_needsInitialIn || wasHidden) && !_dialog.isPlayingInOutAnimation)
            {
                // The Steam loader can finish In before a valid render host exists. Replay its own clip once.
                var module = _dialog.animationModule;
                if (module != null)
                {
                    bool previous = module.isPlayableIgnoreState;
                    try { module.isPlayableIgnoreState = true; _dialog.In(); }
                    finally { module.isPlayableIgnoreState = previous; }
                }
            }
            _needsInitialIn = false;
            _opening = _dialog.isPlayingInOutAnimation;
            var animation = _dialog.animationModule;
            var controller = _dialog.animator?.runtimeAnimatorController;
            _log("In: native=" + _dialog.isIn + " playing=" + _opening
                + " states=" + animation?.inAnimationStateName + "/" + animation?.outAnimationStateName
                + " controller=" + (controller != null ? controller.name : "none"));
        }

        internal void Tick(bool subscriptionStateActive)
        {
            if (!_shown || Root == null) return;
            RefreshHostScale(false);
            if (subscriptionStateActive && (!_opening || _close.IsClosing)) return;
            bool alive = _dialog != null && _dialog.gameObject != null;
            if (subscriptionStateActive)
            {
                if (_opening && alive && _dialog.isInAnimationFinish)
                {
                    _opening = false;
                    _log("In finished: native=true elapsedMs=" + ((Now - _openedAt) * 1000).ToString("F1"));
                }
                return;
            }

            var now = Now;
            if (!_close.IsClosing && _close.Begin(now, AnimationTimeout()))
            {
                _opening = false;
                _closedAt = now;
                if (alive && _dialog.isIn) _dialog.Out();
                _log("Out: waiting for native completion");
            }
            bool finished = alive && _dialog.isOutAnimationFinish;
            if (!_close.CanHide(alive, finished, now, out var timedOut)) return;

            Root.SetActive(false);
            _shown = false;
            _shownEntity = IntPtr.Zero;
            _close.Open();
            _log("Out finished: native=" + finished + " removed=" + !alive + " timeout=" + timedOut
                + " elapsedMs=" + ((now - _closedAt) * 1000).ToString("F1"));
        }

        private void ResolveNativeScaleSource(UISubscriptionPlanDialog dialog)
        {
            var parent = dialog.transform.parent;
            var foreground = GameObject.Find("UI-Foreground");
            if (parent == null || parent.Pointer == Root.transform.Pointer || parent.IsChildOf(Root.transform))
                parent = foreground?.transform.Find("Main") ?? foreground?.transform;

            _nativeUiPlane = parent;
            var nativeCanvas = dialog.GetComponent<Canvas>();
            _sourceCanvas = parent?.GetComponentInParent<Canvas>()?.rootCanvas;
            if (_sourceCanvas == null && nativeCanvas != null && !nativeCanvas.transform.IsChildOf(Root.transform))
                _sourceCanvas = nativeCanvas;
            if (_sourceCanvas != null && _sourceCanvas.transform.IsChildOf(Root.transform)) _sourceCanvas = null;
            _sourceScaler = parent?.GetComponentInParent<CanvasScaler>()
                ?? (_sourceCanvas != null ? _sourceCanvas.GetComponent<CanvasScaler>() : null);
            if (_sourceScaler != null && _sourceScaler.transform.IsChildOf(Root.transform)) _sourceScaler = null;

            _nativeUiCamera = nativeCanvas?.worldCamera ?? _sourceCanvas?.worldCamera
                ?? parent?.GetComponentInParent<MagicView.ViewContainer>()?.viewCamera
                ?? foreground?.GetComponent<MagicView.ViewContainer>()?.viewCamera
                ?? foreground?.GetComponent<Camera>() ?? foreground?.GetComponentInChildren<Camera>(true);
        }

        private bool RefreshHostScale(bool force)
        {
            int width = Screen.width, height = Screen.height;
            if (!force && width == _screenWidth && height == _screenHeight) return true;

            string source;
            if (TryNativeCameraScale(out var pixelScale))
            {
                // Convert the unchanged native parent coordinate system to Overlay pixels.
                // Sampling the parent excludes the window's own animated localScale.
                _hostScaler.uiScaleMode = CanvasScaler.ScaleMode.ConstantPixelSize;
                _hostScaler.scaleFactor = pixelScale;
                _hostCanvas.scaleFactor = pixelScale;
                if (_sourceCanvas != null)
                    _hostScaler.referencePixelsPerUnit = _sourceCanvas.referencePixelsPerUnit;
                source = "native-camera";
            }
            else if (_sourceScaler != null)
            {
                // Copy every native policy parameter, including physical units and DPI fallback.
                _hostScaler.uiScaleMode = _sourceScaler.uiScaleMode;
                _hostScaler.referenceResolution = _sourceScaler.referenceResolution;
                _hostScaler.screenMatchMode = _sourceScaler.screenMatchMode;
                _hostScaler.matchWidthOrHeight = _sourceScaler.matchWidthOrHeight;
                _hostScaler.referencePixelsPerUnit = _sourceScaler.referencePixelsPerUnit;
                _hostScaler.scaleFactor = _sourceScaler.scaleFactor;
                _hostScaler.physicalUnit = _sourceScaler.physicalUnit;
                _hostScaler.fallbackScreenDPI = _sourceScaler.fallbackScreenDPI;
                _hostScaler.defaultSpriteDPI = _sourceScaler.defaultSpriteDPI;
                _hostScaler.dynamicPixelsPerUnit = _sourceScaler.dynamicPixelsPerUnit;
                if (_sourceCanvas != null) _hostCanvas.scaleFactor = _sourceCanvas.scaleFactor;
                source = "native-scaler";
            }
            else return false;

            if (_sourceCanvas != null) _hostCanvas.targetDisplay = _sourceCanvas.targetDisplay;
            _screenWidth = width;
            _screenHeight = height;
            _log("scale: source=" + source + " screen=" + width + "x" + height
                + " plane=" + _nativeUiPlane?.name + " parentScale=" + _nativeUiPlane?.lossyScale
                + " camera=" + _nativeUiCamera?.name + " hostFactor=" + _hostCanvas.scaleFactor.ToString("F5")
                + " reference=" + _sourceScaler?.referenceResolution + " match=" + _sourceScaler?.matchWidthOrHeight);
            return true;
        }

        private bool TryNativeCameraScale(out float pixelScale)
        {
            pixelScale = 0;
            if (_nativeUiPlane == null || _nativeUiCamera == null) return false;
            const float sampleUnits = 100;
            var origin = _nativeUiCamera.WorldToScreenPoint(_nativeUiPlane.TransformPoint(Vector3.zero));
            var horizontal = _nativeUiCamera.WorldToScreenPoint(_nativeUiPlane.TransformPoint(new Vector3(sampleUnits, 0, 0)));
            var vertical = _nativeUiCamera.WorldToScreenPoint(_nativeUiPlane.TransformPoint(new Vector3(0, sampleUnits, 0)));
            if (origin.z <= 0 || horizontal.z <= 0 || vertical.z <= 0) return false;
            float xScale = (float)Math.Sqrt((horizontal.x - origin.x) * (horizontal.x - origin.x)
                + (horizontal.y - origin.y) * (horizontal.y - origin.y)) / sampleUnits;
            float yScale = (float)Math.Sqrt((vertical.x - origin.x) * (vertical.x - origin.x)
                + (vertical.y - origin.y) * (vertical.y - origin.y)) / sampleUnits;
            if (!float.IsFinite(xScale) || !float.IsFinite(yScale) || xScale <= 0 || yScale <= 0
                || Math.Abs(xScale - yScale) > Math.Max(xScale, yScale) * 0.02f) return false;
            pixelScale = (xScale + yScale) * 0.5f;
            return true;
        }

        private double AnimationTimeout()
        {
            double timeout = 2;
            try
            {
                var controller = _dialog?.animator?.runtimeAnimatorController;
                if (controller != null)
                    foreach (var clip in controller.animationClips)
                        if (clip != null) timeout = Math.Max(timeout, clip.length + 1);
            }
            catch { }
            return Math.Min(10, timeout);
        }
    }
}
