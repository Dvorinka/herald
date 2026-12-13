/* herald push service worker (minimal): shows WebPush payloads as
 * notifications and focuses/opens the deep link on click. Payload shape
 * is the worker's {title, body, url, message_id} JSON. */
self.addEventListener("push", (event) => {
  let data = {};
  try {
    data = event.data ? event.data.json() : {};
  } catch {
    data = { title: "herald", body: event.data ? event.data.text() : "" };
  }
  const title = data.title || "herald";
  const url = data.url || "/";
  event.waitUntil(
    self.registration.showNotification(title, {
      body: data.body || "",
      icon: "/favicon.svg",
      data: { url, message_id: data.message_id },
    }),
  );
});

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  const url = (event.notification.data && event.notification.data.url) || "/";
  event.waitUntil(
    clients.matchAll({ type: "window", includeUncontrolled: true }).then((wins) => {
      for (const win of wins) {
        if ("focus" in win) {
          win.focus();
          if ("navigate" in win) win.navigate(url);
          return undefined;
        }
      }
      return clients.openWindow(url);
    }),
  );
});
