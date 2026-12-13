package dev.tdvorak.herald.smsagent

import android.Manifest
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.provider.Telephony
import android.telephony.SmsMessage
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import java.util.TimeZone
import kotlin.concurrent.thread

/**
 * Receives incoming SMS while the polling foreground service runs and
 * reports each (multipart-joined) message to herald's gateway inbound
 * endpoint. Registered by [PollService] at runtime — not in the manifest —
 * so reports only happen while polling is started; the server applies the
 * keyword rules (STOP opt-outs etc.) and answers 201.
 */
class InboundReceiver(
    private val prefs: Prefs,
    private val setStatus: (String) -> Unit,
) : BroadcastReceiver() {

    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action != Telephony.Sms.Intents.SMS_RECEIVED_ACTION) return
        if (!prefs.configured || !prefs.running) return
        if (context.checkSelfPermission(Manifest.permission.RECEIVE_SMS) != PackageManager.PERMISSION_GRANTED) return

        val messages = parse(intent)
        if (messages.isEmpty()) return
        val pending = goAsync()
        thread(name = "herald-inbound") {
            try {
                val client = HeraldClient(prefs.serverUrl, prefs.token)
                for (message in messages) {
                    try {
                        client.reportInbound(
                            fromNumber = message.from,
                            toNumber = message.toIdentifier,
                            body = message.body,
                            providerMessageId = message.providerId,
                            receivedAt = message.receivedAtIso,
                        )
                        prefs.lastInboundAt = System.currentTimeMillis()
                        setStatus("Received SMS from ${message.from} (${message.body.take(24)})")
                    } catch (e: Exception) {
                        setStatus("Received SMS from ${message.from}, but the inbound report failed: ${e.message}")
                    }
                }
            } finally {
                pending.finish()
            }
        }
    }

    private data class Inbound(
        val from: String,
        val toIdentifier: String?,
        val body: String,
        val providerId: String?,
        val receivedAtIso: String,
    )

    private fun parse(intent: Intent): List<Inbound> {
        val pdus = (intent.extras?.get("pdus") as? Array<*>)?.mapNotNull { it as? ByteArray }
            ?: return emptyList()
        val format = intent.getStringExtra("format") ?: SmsMessage.FORMAT_3GPP
        val subscriptionId = intent.getIntExtra("subscription", -1)
        val bySender = LinkedHashMap<String, MutableList<SmsMessage>>()
        for (pdu in pdus) {
            val message = try {
                SmsMessage.createFromPdu(pdu, format)
            } catch (_: Exception) {
                null
            } ?: continue
            val from = message.originatingAddress?.trim().orEmpty()
            if (from.isEmpty()) continue
            bySender.getOrPut(from) { mutableListOf() }.add(message)
        }
        val formatIso = SimpleDateFormat("yyyy-MM-dd'T'HH:mm:ss.SSS'Z'", Locale.US).apply {
            timeZone = TimeZone.getTimeZone("UTC")
        }
        return bySender.map { (from, parts) ->
            val body = parts.joinToString("") { it.messageBody ?: "" }
            val timestamp = parts.firstOrNull()?.timestampMillis ?: 0L
            val receivedAt = if (timestamp > 0L) timestamp else System.currentTimeMillis()
            Inbound(
                from = from,
                toIdentifier = if (subscriptionId >= 0) "subscription:$subscriptionId" else null,
                body = body,
                // No carrier message id reaches the device; the PDU
                // timestamp (plus sender/subscription) is the report id.
                providerId = if (timestamp > 0L) "device-$subscriptionId-$timestamp-${from.hashCode()}" else null,
                receivedAtIso = formatIso.format(Date(receivedAt)),
            )
        }.filter { it.body.isNotEmpty() }
    }

    companion object {
        /** The SMS_RECEIVED_ACTION filter the service registers the receiver with. */
        fun filter(): android.content.IntentFilter =
            android.content.IntentFilter(Telephony.Sms.Intents.SMS_RECEIVED_ACTION)
    }
}
