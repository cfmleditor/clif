// Playwright Java v1.52.0, Page.java (Microsoft, Apache-2.0).
// Overloads share one signature. Unmodelled return types are dynamic.
component {
	public void function onClose(required any handler) {}
	public void function offClose(required any handler) {}
	public void function onConsoleMessage(required any handler) {}
	public void function offConsoleMessage(required any handler) {}
	public void function onCrash(required any handler) {}
	public void function offCrash(required any handler) {}
	public void function onDialog(required any handler) {}
	public void function offDialog(required any handler) {}
	public void function onDOMContentLoaded(required any handler) {}
	public void function offDOMContentLoaded(required any handler) {}
	public void function onDownload(required any handler) {}
	public void function offDownload(required any handler) {}
	public void function onFileChooser(required any handler) {}
	public void function offFileChooser(required any handler) {}
	public void function onFrameAttached(required any handler) {}
	public void function offFrameAttached(required any handler) {}
	public void function onFrameDetached(required any handler) {}
	public void function offFrameDetached(required any handler) {}
	public void function onFrameNavigated(required any handler) {}
	public void function offFrameNavigated(required any handler) {}
	public void function onLoad(required any handler) {}
	public void function offLoad(required any handler) {}
	public void function onPageError(required any handler) {}
	public void function offPageError(required any handler) {}
	public void function onPopup(required any handler) {}
	public void function offPopup(required any handler) {}
	public void function onRequest(required any handler) {}
	public void function offRequest(required any handler) {}
	public void function onRequestFailed(required any handler) {}
	public void function offRequestFailed(required any handler) {}
	public void function onRequestFinished(required any handler) {}
	public void function offRequestFinished(required any handler) {}
	public void function onResponse(required any handler) {}
	public void function offResponse(required any handler) {}
	public void function onWebSocket(required any handler) {}
	public void function offWebSocket(required any handler) {}
	public void function onWorker(required any handler) {}
	public void function offWorker(required any handler) {}
	public any function clock() {}
	public void function addInitScript(required any script) {}
	public any function addScriptTag(any options) {}
	public any function addStyleTag(any options) {}
	public void function bringToFront() {}
	public void function check(required any selector, any options) {}
	public void function click(required any selector, any options) {}
	public void function close(any options) {}
	public string function content() {}
	public com.microsoft.playwright.BrowserContext function context() {}
	public void function dblclick(required any selector, any options) {}
	public void function dispatchEvent(required any selector, required any type, any eventInit, any options) {}
	public void function dragAndDrop(required any source, required any target, any options) {}
	public void function emulateMedia(any options) {}
	public any function evalOnSelector(required any selector, required any expression, any arg, any options) {}
	public any function evalOnSelectorAll(required any selector, required any expression, any arg) {}
	public any function evaluate(required any expression, any arg) {}
	public any function evaluateHandle(required any expression, any arg) {}
	public void function exposeBinding(required any name, required any callback, any options) {}
	public void function exposeFunction(required any name, required any callback) {}
	public void function fill(required any selector, required any value, any options) {}
	public void function focus(required any selector, any options) {}
	public any function frame(required any name) {}
	public any function frameByUrl(required any url) {}
	public any function frameLocator(required any selector) {}
	public any function frames() {}
	public string function getAttribute(required any selector, required any name, any options) {}
	public com.microsoft.playwright.Locator function getByAltText(required any text, any options) {}
	public com.microsoft.playwright.Locator function getByLabel(required any text, any options) {}
	public com.microsoft.playwright.Locator function getByPlaceholder(required any text, any options) {}
	public com.microsoft.playwright.Locator function getByRole(required any role, any options) {}
	public com.microsoft.playwright.Locator function getByTestId(required any testId) {}
	public com.microsoft.playwright.Locator function getByText(required any text, any options) {}
	public com.microsoft.playwright.Locator function getByTitle(required any text, any options) {}
	public any function goBack(any options) {}
	public any function goForward(any options) {}
	public void function requestGC() {}
	public any function navigate(required any url, any options) {}
	public void function hover(required any selector, any options) {}
	public string function innerHTML(required any selector, any options) {}
	public string function innerText(required any selector, any options) {}
	public string function inputValue(required any selector, any options) {}
	public boolean function isChecked(required any selector, any options) {}
	public boolean function isClosed() {}
	public boolean function isDisabled(required any selector, any options) {}
	public boolean function isEditable(required any selector, any options) {}
	public boolean function isEnabled(required any selector, any options) {}
	public boolean function isHidden(required any selector, any options) {}
	public boolean function isVisible(required any selector, any options) {}
	public com.microsoft.playwright.Keyboard function keyboard() {}
	public com.microsoft.playwright.Locator function locator(required any selector, any options) {}
	public any function mainFrame() {}
	public any function mouse() {}
	public void function onceDialog(required any handler) {}
	public com.microsoft.playwright.Page function opener() {}
	public void function pause() {}
	public any function pdf(any options) {}
	public void function press(required any selector, required any key, any options) {}
	public any function querySelector(required any selector, any options) {}
	public any function querySelectorAll(required any selector) {}
	public void function addLocatorHandler(required any locator, required any handler, any options) {}
	public void function removeLocatorHandler(required any locator) {}
	public any function reload(any options) {}
	public any function request() {}
	public void function route(required any url, required any handler, any options) {}
	public void function routeFromHAR(required any har, any options) {}
	public void function routeWebSocket(required any url, required any handler) {}
	public any function screenshot(any options) {}
	public any function selectOption(required any selector, required any values, any options) {}
	public void function setChecked(required any selector, required any checked, any options) {}
	public void function setContent(required any html, any options) {}
	public void function setDefaultNavigationTimeout(required any timeout) {}
	public void function setDefaultTimeout(required any timeout) {}
	public void function setExtraHTTPHeaders(required any headers) {}
	public void function setInputFiles(required any selector, required any files, any options) {}
	public void function setViewportSize(required any width, required any height) {}
	public void function tap(required any selector, any options) {}
	public string function textContent(required any selector, any options) {}
	public string function title() {}
	public any function touchscreen() {}
	public void function type(required any selector, required any text, any options) {}
	public void function uncheck(required any selector, any options) {}
	public void function unrouteAll() {}
	public void function unroute(required any url, any handler) {}
	public string function url() {}
	public any function video() {}
	public any function viewportSize() {}
	public com.microsoft.playwright.Page function waitForClose(required any options, any callback) {}
	public any function waitForConsoleMessage(required any options, any callback) {}
	public any function waitForDownload(required any options, any callback) {}
	public any function waitForFileChooser(required any options, any callback) {}
	public any function waitForFunction(required any expression, any arg, any options) {}
	public void function waitForLoadState(any state, any options) {}
	public any function waitForNavigation(required any options, any callback) {}
	public com.microsoft.playwright.Page function waitForPopup(required any options, any callback) {}
	public any function waitForRequest(required any urlOrPredicate, required any options, any callback) {}
	public any function waitForRequestFinished(required any options, any callback) {}
	public any function waitForResponse(required any urlOrPredicate, required any options, any callback) {}
	public any function waitForSelector(required any selector, any options) {}
	public void function waitForCondition(required any condition, any options) {}
	public void function waitForTimeout(required any timeout) {}
	public void function waitForURL(required any url, any options) {}
	public any function waitForWebSocket(required any options, any callback) {}
	public any function waitForWorker(required any options, any callback) {}
	public any function workers() {}
}
