package dev.tapit.core

import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.LuminanceSource
import com.google.zxing.PlanarYUVLuminanceSource
import com.google.zxing.RGBLuminanceSource
import com.google.zxing.ReaderException
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.qrcode.QRCodeReader

// Kept independent of Android so the same implementation can be checked
// against a set of desktop-generated PNGs without a phone or a camera.
internal object QrReader {
  private fun read(source: LuminanceSource, imported: Boolean): String? {
    val image = BinaryBitmap(HybridBinarizer(source))
    fun attempt(hint: DecodeHintType) = try {
      QRCodeReader().decode(image, mapOf(hint to true)).text
    } catch (_: ReaderException) { null }
    return attempt(DecodeHintType.TRY_HARDER) ?:
      if (imported) attempt(DecodeHintType.PURE_BARCODE) else null
  }

  fun camera(source: LuminanceSource) = read(source, false)

  fun image(width: Int, height: Int, pixels: IntArray): String? {
    if (width !in 1..2048 || height !in 1..2048 || pixels.size != width * height) return null
    val source = RGBLuminanceSource(width, height, pixels)
    read(source, true)?.let { return it }
    // Some perfectly square exports defeat ZXing's initial finder pattern
    // selection. Retry from the perpendicular axis, without scaling or cropping.
    val y = source.matrix
    val rotated = ByteArray(y.size)
    for (row in 0 until height) for (column in 0 until width) {
      rotated[(width - column - 1) * height + row] = y[row * width + column]
    }
    return read(PlanarYUVLuminanceSource(rotated, height, width, 0, 0, height, width, false), true)
  }
}
