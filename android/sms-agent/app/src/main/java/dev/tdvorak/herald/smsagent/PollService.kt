package dev.tdvorak.herald.smsagent

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.app.Activity
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.PackageManager
import android.content.pm.ServiceInfo
import android.os.BatteryManager
import android.os.Build
import android.os.IBinder
import android.os.SystemClock
import android.telephony.CellInfo
import android.telephony.CellSignalStrengthGsm
import android.telephony.CellSignalStrengthLte
import android.telephony.SmsManager
import android.telephony.TelephonyManager
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import kotlin.concurrent.thread

/**
 * Long-polls the herald SMS gateway and sends jobs with the default SMS
 * subscription. One job at a time: a message is reported failed only when
 * the radio genuinely refused it, and the server decides any retry.
 */
class PollService : Service() {

    @Volatile private var stopped = false
    private lateinit var prefs: Prefs
    private var inboundReceiver: InboundReceiver? = null

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        prefs = Prefs(this)
        startForegroundWithNotification()
        registerInboundReceiver()
    }

    /** Inbound reports only happen while this foreground service runs. */
    private fun registerInboundReceiver() {
        if (inboundReceiver != null) return
        val receiver = InboundReceiver(prefs) { line -> setStatus(line) }
        val filter = InboundReceiver.filter()
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            // SMS_RECEIVED_ACTION is a system protected broadcast: on
            // API 33+ it must be RECEIVER_EXPORTED to reach a dynamically
            // registered receiver.
            registerReceiver(receiver, filter, RECEIVER_EXPORTED)
        } else {
            @Suppress("UnspecifiedRegisterReceiverFlag") registerReceiver(receiver, filter)
        }
        inboundReceiver = receiver
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (!prefs.configured || !prefs.running) {
            stopSelf()
            return START_NOT_STICKY
        }
        if (worker?.isAlive != true) {
            worker = thread(name = "herald-poll") { loop() }
        }
        return START_STICKY
    }

    override fun onDestroy() {
        stopped = true
        worker?.interrupt()
        inboundReceiver?.let {
            try { unregisterReceiver(it) } catch (_: IllegalArgumentException) { }
            inboundReceiver = null
        }
        super.onDestroy()
    }

    private var worker: Thread? = null

    private tailrec fun loop() {
        val client = HeraldClient(prefs.serverUrl, prefs.token)
        var backoffMs = 1_000L
        var nextHeartbeatAt = 0L
        while (!stopped) {
            try {
                val now = System.currentTimeMillis()
                if (now >= nextHeartbeatAt) {
                    val interval = try {
                        val seconds = client.heartbeat(batteryPercent(), signalDbm(), appVersion())
                        prefs.minIntervalSeconds = seconds.coerceIn(10, 3_600)
                        prefs.lastHeartbeatAt = System.currentTimeMillis()
                        prefs.minIntervalSeconds
                    } catch (e: Exception) {
                        60
                    }
                    nextHeartbeatAt = System.currentTimeMillis() + interval * 1_000L
                }
                val job = client.poll()
                prefs.lastPollAt = System.currentTimeMillis()
                backoffMs = 1_000L
                if (job == null) {
                    setStatus("Polling — no job (${stamp(prefs.lastPollAt)})")
                } else {
                    prefs.lastJobAt = System.currentTimeMillis()
                    setStatus("Sending ${job.messageId} to ${job.to}")
                    val outcome = sendSms(job)
                    try {
                        client.reportResult(job.messageId, outcome.first, outcome.second)
                    } catch (e: Exception) {
                        // The SMS already went out (or definitively failed); a
                        // lost report is surfaced on the status line, and the
                        // next poll cycle reports nothing twice by design.
                        setStatus("Sent ${job.messageId}, but the result report failed: ${e.message}")
                    }
                    if (outcome.first) setStatus("Sent ${job.messageId} (${stamp(prefs.lastJobAt)})")
                }
            } catch (e: InterruptedException) {
                return
            } catch (e: Exception) {
                setStatus("Connection problem (${e.message}); retrying in ${backoffMs / 1000}s")
                try {
                    Thread.sleep(backoffMs)
                } catch (ie: InterruptedException) {
                    return
                }
                backoffMs = (backoffMs * 2).coerceAtMost(MAX_BACKOFF_MS)
            }
        }
    }

    /**
     * Sends one job and waits for the radio's sent confirmation (no delivery
     * report is requested in v1). Returns (sent, error) for the result call.
     */
    private fun sendSms(job: Job): Pair<Boolean, String?> {
        if (checkSelfPermission(Manifest.permission.SEND_SMS) != PackageManager.PERMISSION_GRANTED) {
            return false to "SEND_SMS permission is not granted"
        }
        val sms = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            getSystemService(SmsManager::class.java)
        } else {
            @Suppress("DEPRECATION") SmsManager.getDefault()
        } ?: return false to "SmsManager unavailable"
        val latch = CountDownLatch(1)
        val resultCode = AtomicInteger(Int.MIN_VALUE)
        val receiver = object : BroadcastReceiver() {
            override fun onReceive(context: Context?, intent: Intent?) {
                resultCode.set(this.resultCode)
                latch.countDown()
            }
        }
        val action = "dev.tdvorak.herald.smsagent.SENT_${job.messageId.hashCode()}_${SystemClock.elapsedRealtimeNanos()}"
        val filter = IntentFilter(action)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            registerReceiver(receiver, filter, RECEIVER_NOT_EXPORTED)
        } else {
            @Suppress("UnspecifiedRegisterReceiverFlag") registerReceiver(receiver, filter)
        }
        val sentIntent = PendingIntent.getBroadcast(
            this, 0, Intent(action), PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        return try {
            val parts = sms.divideMessage(job.body)
            if (parts.size > 1) {
                sms.sendMultipartTextMessage(job.to, null, parts, ArrayList(parts.map { sentIntent }), null)
            } else {
                sms.sendTextMessage(job.to, null, job.body, sentIntent, null)
            }
            if (!latch.await(60, TimeUnit.SECONDS)) {
                false to "Timed out waiting for the radio to accept the message"
            } else if (resultCode.get() == Activity.RESULT_OK) {
                true to null
            } else {
                false to "Radio refused the message (result ${resultCode.get()})"
            }
        } catch (e: Exception) {
            false to (e.message ?: e.javaClass.simpleName)
        } finally {
            try { unregisterReceiver(receiver) } catch (_: IllegalArgumentException) { }
        }
    }

    private fun batteryPercent(): Int? {
        return try {
            val intent = registerReceiver(null, IntentFilter(Intent.ACTION_BATTERY_CHANGED))
            val level = intent?.getIntExtra(BatteryManager.EXTRA_LEVEL, -1) ?: -1
            val scale = intent?.getIntExtra(BatteryManager.EXTRA_SCALE, -1) ?: -1
            if (level >= 0 && scale > 0) (level * 100 / scale) else null
        } catch (_: Exception) {
            null
        }
    }

    private fun signalDbm(): Int? {
        return try {
            val tm = getSystemService(TelephonyManager::class.java) ?: return null
            @Suppress("DEPRECATION") val cells: List<CellInfo> = tm.allCellInfo ?: emptyList()
            for (cell in cells) {
                when (val strength = cell.cellSignalStrength) {
                    is CellSignalStrengthGsm -> return strength.dbm
                    is CellSignalStrengthLte -> return strength.dbm
                }
            }
            null
        } catch (_: Exception) {
            null
        }
    }

    private fun appVersion(): String? {
        return try {
            packageManager.getPackageInfo(packageName, 0).versionName
        } catch (_: Exception) {
            null
        }
    }

    private fun setStatus(line: String) {
        prefs.statusLine = line
    }

    private fun stamp(ms: Long): String =
        if (ms == 0L) "never" else java.text.SimpleDateFormat("HH:mm:ss", java.util.Locale.US).format(java.util.Date(ms))

    private fun startForegroundWithNotification() {
        val channelId = "herald_sms_poll"
        val manager = getSystemService(NotificationManager::class.java)
        manager.createNotificationChannel(
            NotificationChannel(channelId, "SMS polling", NotificationManager.IMPORTANCE_LOW),
        )
        val open = PendingIntent.getActivity(
            this, 0, Intent(this, MainActivity::class.java),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val notification: Notification = Notification.Builder(this, channelId)
            .setContentTitle("herald SMS agent")
            .setContentText("Polling herald for SMS jobs")
            .setSmallIcon(android.R.drawable.stat_notify_sync)
            .setContentIntent(open)
            .setOngoing(true)
            .build()
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            startForeground(1, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_CONNECTED_DEVICE)
        } else {
            startForeground(1, notification)
        }
    }

    private companion object {
        const val MAX_BACKOFF_MS = 60_000L
    }
}
