package dev.tapit.core

import android.content.Context
import android.graphics.BitmapFactory
import android.net.Uri
import androidx.camera.core.CameraSelector
import androidx.camera.core.ImageProxy
import androidx.camera.view.CameraController
import androidx.camera.view.LifecycleCameraController
import androidx.camera.view.PreviewView
import androidx.core.content.ContextCompat
import androidx.lifecycle.LifecycleOwner
import com.google.zxing.PlanarYUVLuminanceSource
import expo.modules.kotlin.AppContext
import expo.modules.kotlin.viewevent.EventDispatcher
import expo.modules.kotlin.views.ExpoView
import java.io.File
import java.util.UUID
import java.util.concurrent.Executors

// JS receives only a one-use ticket. The QR string is never an event payload.
internal object Capture {
  private var entry: Pair<String, String>? = null
  @Synchronized fun offer(text: String): String {
    val ticket = UUID.randomUUID().toString()
    entry = ticket to text
    return ticket
  }
  @Synchronized fun take(ticket: String): String? {
    val pair = entry ?: return null
    if (ticket != pair.first) return null
    entry = null
    return pair.second
  }
  @Synchronized fun clear() { entry = null }
}

// ImagePicker returns a cache copy. Refuse arbitrary paths or content URIs.
internal fun readInvitation(context: Context, source: String): String? {
  val uri = Uri.parse(source)
  if (uri.scheme != "file") return null
  val file = File(uri.path ?: return null).canonicalFile
  if (!file.toPathSafe(context.cacheDir.canonicalFile)) return null
  val options = BitmapFactory.Options().apply { inJustDecodeBounds = true; inSampleSize = 1 }
  BitmapFactory.decodeFile(file.path, options)
  if (options.outWidth !in 1..32768 || options.outHeight !in 1..32768) return null
  while (maxOf(options.outWidth, options.outHeight) > 2048 * options.inSampleSize) options.inSampleSize *= 2
  options.inJustDecodeBounds = false
  val image = BitmapFactory.decodeFile(file.path, options) ?: return null
  val width = image.width
  val height = image.height
  return try {
    val pixels = IntArray(width * height)
    image.getPixels(pixels, 0, width, 0, 0, width, height)
    QrReader.image(width, height, pixels)
  } finally { image.recycle() }
}

private fun File.toPathSafe(root: File) = parentFile == File(root, "ImagePicker") &&
  isFile && length() in 1..(40L * 1024 * 1024)

class InvitationPreview(context: Context, appContext: AppContext) : ExpoView(context, appContext) {
  override val shouldUseAndroidLayout = true
  private val preview = PreviewView(context).apply { implementationMode = PreviewView.ImplementationMode.COMPATIBLE }
  private val onResult by EventDispatcher<Map<String, String>>()
  private var controller: LifecycleCameraController? = null
  private var executor: java.util.concurrent.ExecutorService? = null
  private var generation = 0
  init { addView(preview, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT)) }

  override fun onAttachedToWindow() {
    super.onAttachedToWindow()
    val current = ++generation
    try {
      val owner = appContext.currentActivity as? LifecycleOwner ?: return failed(current)
      val camera = LifecycleCameraController(context)
      controller = camera
      camera.setEnabledUseCases(CameraController.IMAGE_ANALYSIS)
      val ready = camera.initializationFuture
      ready.addListener({
        if (current == generation) {
          try {
            ready.get()
            camera.cameraSelector = when {
              camera.hasCamera(CameraSelector.DEFAULT_BACK_CAMERA) -> CameraSelector.DEFAULT_BACK_CAMERA
              camera.hasCamera(CameraSelector.DEFAULT_FRONT_CAMERA) -> CameraSelector.DEFAULT_FRONT_CAMERA
              else -> { failed(current); return@addListener }
            }
            val io = Executors.newSingleThreadExecutor()
            executor = io
            camera.setImageAnalysisAnalyzer(io) { frame ->
              val qr = try { decodeFrame(frame) } catch (_: Exception) { null } finally { frame.close() }
              if (qr != null) post {
                if (current == generation) {
                  releaseCamera()
                  onResult(mapOf("ticket" to Capture.offer(qr)))
                }
              }
            }
            preview.controller = camera
            camera.bindToLifecycle(owner)
          } catch (_: Exception) { failed(current) }
        }
      }, ContextCompat.getMainExecutor(context))
    } catch (_: Exception) { failed(current) }
  }

  private fun decodeFrame(frame: ImageProxy): String? {
    val plane = frame.planes.first()
    val data = plane.buffer.duplicate()
    val w = frame.width
    val h = frame.height
    if (plane.pixelStride != 1 || w !in 1..4096 || h !in 1..4096) return null
    val pixels = ByteArray(w * h)
    for (row in 0 until h) {
      data.position(row * plane.rowStride)
      data.get(pixels, row * w, w)
    }
    return QrReader.camera(PlanarYUVLuminanceSource(pixels, w, h, 0, 0, w, h, false))
  }

  private fun failed(current: Int) {
    if (current != generation) return
    releaseCamera()
    onResult(mapOf("error" to "scan_unavailable"))
  }
  private fun releaseCamera() {
    generation++
    controller?.clearImageAnalysisAnalyzer()
    controller?.unbind()
    preview.controller = null
    controller = null
    executor?.shutdown()
    executor = null
  }
  override fun onDetachedFromWindow() {
    releaseCamera()
    super.onDetachedFromWindow()
  }
}
