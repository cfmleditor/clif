// Playwright Java v1.52.0, Locator.java (Microsoft, Apache-2.0).
// Overloads share one signature. Unmodelled return types are dynamic.
component {
	public any function all() {}
	public any function allInnerTexts() {}
	public any function allTextContents() {}
	public com.microsoft.playwright.Locator function and(required any locator) {}
	public string function ariaSnapshot(any options) {}
	public void function blur(any options) {}
	public any function boundingBox(any options) {}
	public void function check(any options) {}
	public void function clear(any options) {}
	public void function click(any options) {}
	public numeric function count() {}
	public void function dblclick(any options) {}
	public void function dispatchEvent(required any type, any eventInit, any options) {}
	public void function dragTo(required any target, any options) {}
	public any function elementHandle(any options) {}
	public any function elementHandles() {}
	public any function contentFrame() {}
	public any function evaluate(required any expression, any arg, any options) {}
	public any function evaluateAll(required any expression, any arg) {}
	public any function evaluateHandle(required any expression, any arg, any options) {}
	public void function fill(required any value, any options) {}
	public com.microsoft.playwright.Locator function filter(any options) {}
	public com.microsoft.playwright.Locator function first() {}
	public void function focus(any options) {}
	public any function frameLocator(required any selector) {}
	public string function getAttribute(required any name, any options) {}
	public com.microsoft.playwright.Locator function getByAltText(required any text, any options) {}
	public com.microsoft.playwright.Locator function getByLabel(required any text, any options) {}
	public com.microsoft.playwright.Locator function getByPlaceholder(required any text, any options) {}
	public com.microsoft.playwright.Locator function getByRole(required any role, any options) {}
	public com.microsoft.playwright.Locator function getByTestId(required any testId) {}
	public com.microsoft.playwright.Locator function getByText(required any text, any options) {}
	public com.microsoft.playwright.Locator function getByTitle(required any text, any options) {}
	public void function highlight() {}
	public void function hover(any options) {}
	public string function innerHTML(any options) {}
	public string function innerText(any options) {}
	public string function inputValue(any options) {}
	public boolean function isChecked(any options) {}
	public boolean function isDisabled(any options) {}
	public boolean function isEditable(any options) {}
	public boolean function isEnabled(any options) {}
	public boolean function isHidden(any options) {}
	public boolean function isVisible(any options) {}
	public com.microsoft.playwright.Locator function last() {}
	public com.microsoft.playwright.Locator function locator(required any selectorOrLocator, any options) {}
	public com.microsoft.playwright.Locator function nth(required any index) {}
	public com.microsoft.playwright.Locator function or(required any locator) {}
	public com.microsoft.playwright.Page function page() {}
	public void function press(required any key, any options) {}
	public void function pressSequentially(required any text, any options) {}
	public any function screenshot(any options) {}
	public void function scrollIntoViewIfNeeded(any options) {}
	public any function selectOption(required any values, any options) {}
	public void function selectText(any options) {}
	public void function setChecked(required any checked, any options) {}
	public void function setInputFiles(required any files, any options) {}
	public void function tap(any options) {}
	public string function textContent(any options) {}
	public void function type(required any text, any options) {}
	public void function uncheck(any options) {}
	public void function waitFor(any options) {}
}
