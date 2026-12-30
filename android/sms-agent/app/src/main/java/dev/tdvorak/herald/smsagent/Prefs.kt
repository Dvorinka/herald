package dev.tdvorak.herald.smsagent

import android.content.Context
import android.content.SharedPreferences
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/** Configuration and last-activity status, persisted across process death. */
class Prefs(context: Context) {
    private val sp: SharedPreferences =
        context.applicationContext.getSharedPreferences("herald_sms_agent", Context.MODE_PRIVATE)

    init {
        // Migrate a token stored in plaintext by an older build into the
        // Android Keystore-backed sealed form, then drop the plaintext copy.
        val legacy = sp.getString("token", null)
        if (!legacy.isNullOrBlank() && sp.getString("token_enc", null).isNullOrBlank()) {
            sp.edit().putString("token_enc", seal(legacy.trim())).remove("token").apply()
        }
    }

    var serverUrl: String
        get() = sp.getString("server_url", "") ?: ""
        set(v) = sp.edit().putString("server_url", v.trim().trimEnd('/')).apply()

    /** The one-time device token issued when the android sender was created. */
    var token: String
        get() = unseal(sp.getString("token_enc", "") ?: "")
        set(v) = sp.edit().putString("token_enc", seal(v.trim())).remove("token").apply()

    /** True after the user pressed Start; BootReceiver restarts polling only then. */
    var running: Boolean
        get() = sp.getBoolean("running", false)
        set(v) = sp.edit().putBoolean("running", v).apply()

    /** Interval the server last asked for via heartbeat, in seconds. */
    var minIntervalSeconds: Int
        get() = sp.getInt("min_interval_seconds", 60)
        set(v) = sp.edit().putInt("min_interval_seconds", v).apply()

    var statusLine: String
        get() = sp.getString("status_line", "Stopped") ?: "Stopped"
        set(v) = sp.edit().putString("status_line", v).apply()

    var lastPollAt: Long
        get() = sp.getLong("last_poll_at", 0L)
        set(v) = sp.edit().putLong("last_poll_at", v).apply()

    var lastJobAt: Long
        get() = sp.getLong("last_job_at", 0L)
        set(v) = sp.edit().putLong("last_job_at", v).apply()

    var lastHeartbeatAt: Long
        get() = sp.getLong("last_heartbeat_at", 0L)
        set(v) = sp.edit().putLong("last_heartbeat_at", v).apply()

    var lastInboundAt: Long
        get() = sp.getLong("last_inbound_at", 0L)
        set(v) = sp.edit().putLong("last_inbound_at", v).apply()

    val configured: Boolean get() = serverUrl.isNotBlank() && token.isNotBlank()

    private fun key(): SecretKey {
        val store = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
        (store.getKey(KEY_ALIAS, null) as? SecretKey)?.let { return it }
        val generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore")
        generator.init(
            KeyGenParameterSpec.Builder(
                KEY_ALIAS,
                KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT,
            )
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .build(),
        )
        return generator.generateKey()
    }

    private fun seal(plain: String): String {
        if (plain.isEmpty()) return ""
        return try {
            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
            cipher.init(Cipher.ENCRYPT_MODE, key())
            val iv = cipher.iv
            val body = cipher.doFinal(plain.toByteArray(Charsets.UTF_8))
            Base64.encodeToString(iv, Base64.NO_WRAP) + "." + Base64.encodeToString(body, Base64.NO_WRAP)
        } catch (_: Exception) {
            ""
        }
    }

    private fun unseal(sealed: String): String {
        if (sealed.isEmpty()) return ""
        return try {
            val parts = sealed.split(".", limit = 2)
            if (parts.size != 2) return ""
            val iv = Base64.decode(parts[0], Base64.NO_WRAP)
            val body = Base64.decode(parts[1], Base64.NO_WRAP)
            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
            cipher.init(Cipher.DECRYPT_MODE, key(), GCMParameterSpec(128, iv))
            String(cipher.doFinal(body), Charsets.UTF_8)
        } catch (_: Exception) {
            ""
        }
    }

    private companion object {
        const val KEY_ALIAS = "herald_sms_agent_token"
    }
}
