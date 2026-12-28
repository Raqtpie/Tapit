package dev.tapit.core

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import org.json.JSONArray
import org.json.JSONObject
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

internal object TapitCore {
  init { System.loadLibrary("tapit") }
  private external fun exchange(bytes: ByteArray): ByteArray
  fun call(input: JSONObject) = JSONObject(String(exchange(input.toString().toByteArray()), Charsets.UTF_8))
}

// Only public metadata and opaque connection handles cross into JavaScript.
internal class Vault(context: Context) {
  private val prefs = context.getSharedPreferences("tapit.devices.v1", Context.MODE_PRIVATE)
  private val keys = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
  private fun alias(id: String) = "dev.tapit.link.$id"
  private fun cipher() = Cipher.getInstance("AES/GCM/NoPadding")

  fun put(id: String, record: JSONObject) {
    val gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore")
    gen.init(KeyGenParameterSpec.Builder(alias(id), KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
      .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
      .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
      .setKeySize(256).build())
    val cipher = cipher()
    val aes = (keys.getKey(alias(id),null) as? SecretKey) ?: gen.generateKey()
    cipher.init(Cipher.ENCRYPT_MODE, aes)
    cipher.updateAAD(id.toByteArray())
    val data = cipher.iv + cipher.doFinal(record.toString().toByteArray())
    check(prefs.edit().putString(id, Base64.encodeToString(data, Base64.NO_WRAP)).commit())
  }

  fun get(id: String): JSONObject {
    val blob = Base64.decode(requireNotNull(prefs.getString(id, null)), Base64.NO_WRAP)
    val cipher = cipher()
    cipher.init(Cipher.DECRYPT_MODE, keys.getKey(alias(id), null) as SecretKey, GCMParameterSpec(128, blob, 0, 12))
    cipher.updateAAD(id.toByteArray())
    return JSONObject(String(cipher.doFinal(blob, 12, blob.size - 12), Charsets.UTF_8))
  }
  fun devices(): JSONArray = JSONArray().also { result ->
    for (id in prefs.all.keys) {
      val info = try {
        val stored = get(id)
        check(stored.getString("device") == id && stored.getString("record").isNotEmpty())
        JSONObject().put("device",id).put("name",stored.optString("name"))
          .put("pin",stored.getString("pin")).put("relay",stored.getString("relay"))
      } catch (_: Exception) {
        // A missing Keystore entry must not prevent access to other computers.
        JSONObject().put("device",id).put("locked",true)
      }
      result.put(info)
    }
  }
  fun forget(id: String) {
    // Persist removal first. A retry can still clean up an orphaned key.
    check(prefs.edit().remove(id).commit())
    if (keys.containsAlias(alias(id))) keys.deleteEntry(alias(id))
  }
}
