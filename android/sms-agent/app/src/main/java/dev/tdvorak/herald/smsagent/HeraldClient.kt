package dev.tdvorak.herald.smsagent

import org.json.JSONObject
import java.io.IOException
import java.net.HttpURLConnection
import java.net.URL

data class Job(val messageId: String, val to: String, val body: String)

/**
 * The herald SMS gateway client (the sms-gateway endpoints, Bearer device token).
 * Plain HttpURLConnection on purpose: no third-party HTTP dependency.
 */
class HeraldClient(private val baseUrl: String, private val token: String) {

    /** Server holds the request open (long-poll); null means "no job" (204). */
    fun poll(): Job? {
        val (code, body) = post("/v1/sms-gateway/poll", JSONObject(), readTimeoutMs = 40_000)
        if (code == 204) return null
        if (code != 200) throw IOException("poll failed: HTTP $code ${body.take(200)}")
        val json = JSONObject(body)
        return Job(
            messageId = json.getString("message_id"),
            to = json.getString("to"),
            body = json.getString("body"),
        )
    }

    fun reportResult(messageId: String, sent: Boolean, error: String?, providerMessageId: String? = null) {
        val payload = JSONObject()
            .put("message_id", messageId)
            .put("status", if (sent) "sent" else "failed")
        if (!error.isNullOrBlank()) payload.put("error", error)
        if (!providerMessageId.isNullOrBlank()) payload.put("provider_message_id", providerMessageId)
        val (code, body) = post("/v1/sms-gateway/result", payload)
        if (code !in 200..299) throw IOException("result failed: HTTP $code ${body.take(200)}")
    }

    /**
     * Reports one received SMS to the gateway inbound endpoint. [toNumber]
     * is the receiving subscription identifier when the device cannot name
     * its own number (e.g. "subscription:1"); [receivedAt] is ISO-8601 UTC.
     * Throws on any non-2xx so the caller can leave the failure on the
     * status line (the message is not re-queued locally).
     */
    fun reportInbound(fromNumber: String, toNumber: String?, body: String, providerMessageId: String?, receivedAt: String) {
        val payload = JSONObject()
            .put("from_number", fromNumber)
            .put("body", body)
            .put("received_at", receivedAt)
        if (!toNumber.isNullOrBlank()) payload.put("to_number", toNumber)
        if (!providerMessageId.isNullOrBlank()) payload.put("provider_message_id", providerMessageId)
        val (code, respBody) = post("/v1/sms-gateway/inbound", payload)
        if (code !in 200..299) throw IOException("inbound report failed: HTTP $code ${respBody.take(200)}")
    }

    /** Returns the server-requested heartbeat interval in seconds. */
    fun heartbeat(batteryPercent: Int?, signalDbm: Int?, appVersion: String?): Int {
        val payload = JSONObject()
        if (batteryPercent != null) payload.put("battery_percent", batteryPercent)
        if (signalDbm != null) payload.put("signal_dbm", signalDbm)
        if (!appVersion.isNullOrBlank()) payload.put("app_version", appVersion)
        val (code, body) = post("/v1/sms-gateway/heartbeat", payload)
        if (code !in 200..299) throw IOException("heartbeat failed: HTTP $code ${body.take(200)}")
        val json = JSONObject(body)
        return if (json.has("min_interval_seconds")) json.optInt("min_interval_seconds", 60) else 60
    }

    private fun post(path: String, payload: JSONObject, readTimeoutMs: Int = 15_000): Pair<Int, String> {
        val conn = (URL(baseUrl.trimEnd('/') + path).openConnection() as HttpURLConnection).apply {
            requestMethod = "POST"
            connectTimeout = 10_000
            readTimeout = readTimeoutMs
            doOutput = true
            setRequestProperty("Authorization", "Bearer $token")
            setRequestProperty("Content-Type", "application/json")
            setRequestProperty("Accept", "application/json")
        }
        return try {
            conn.outputStream.use { it.write(payload.toString().toByteArray(Charsets.UTF_8)) }
            val code = conn.responseCode
            val stream = if (code in 200..299) conn.inputStream else conn.errorStream
            val text = stream?.readBytes()?.toString(Charsets.UTF_8) ?: ""
            code to text
        } finally {
            conn.disconnect()
        }
    }
}
