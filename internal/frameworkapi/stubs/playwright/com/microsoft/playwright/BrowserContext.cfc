// Playwright Java v1.52.0, BrowserContext.java (Microsoft, Apache-2.0).
// Overloads share one signature. Unmodelled return types are dynamic.
component {
	public void function onBackgroundPage(required any handler) {}
	public void function offBackgroundPage(required any handler) {}
	public void function onClose(required any handler) {}
	public void function offClose(required any handler) {}
	public void function onConsoleMessage(required any handler) {}
	public void function offConsoleMessage(required any handler) {}
	public void function onDialog(required any handler) {}
	public void function offDialog(required any handler) {}
	public void function onPage(required any handler) {}
	public void function offPage(required any handler) {}
	public void function onWebError(required any handler) {}
	public void function offWebError(required any handler) {}
	public void function onRequest(required any handler) {}
	public void function offRequest(required any handler) {}
	public void function onRequestFailed(required any handler) {}
	public void function offRequestFailed(required any handler) {}
	public void function onRequestFinished(required any handler) {}
	public void function offRequestFinished(required any handler) {}
	public void function onResponse(required any handler) {}
	public void function offResponse(required any handler) {}
	public any function clock() {}
	public void function addCookies(required any cookies) {}
	public void function addInitScript(required any script) {}
	public any function backgroundPages() {}
	public any function browser() {}
	public void function clearCookies(any options) {}
	public void function clearPermissions() {}
	public void function close(any options) {}
	public any function cookies(any urls) {}
	public void function exposeBinding(required any name, required any callback, any options) {}
	public void function exposeFunction(required any name, required any callback) {}
	public void function grantPermissions(required any permissions, any options) {}
	public any function newCDPSession(required any page) {}
	public com.microsoft.playwright.Page function newPage() {}
	public any function pages() {}
	public any function request() {}
	public void function route(required any url, required any handler, any options) {}
	public void function routeFromHAR(required any har, any options) {}
	public void function routeWebSocket(required any url, required any handler) {}
	public void function setDefaultNavigationTimeout(required any timeout) {}
	public void function setDefaultTimeout(required any timeout) {}
	public void function setExtraHTTPHeaders(required any headers) {}
	public void function setGeolocation(required any geolocation) {}
	public void function setOffline(required any offline) {}
	public string function storageState(any options) {}
	public any function tracing() {}
	public void function unrouteAll() {}
	public void function unroute(required any url, any handler) {}
	public void function waitForCondition(required any condition, any options) {}
	public any function waitForConsoleMessage(required any options, any callback) {}
	public com.microsoft.playwright.Page function waitForPage(required any options, any callback) {}
}
