// Stub for org.apache.commons.imaging.Imaging
component {
	org.apache.commons.imaging.ImageInfo function getImageInfo(required any source, string filename) {}
	any function getImageSize(required any source, string filename) {}
	any function getMetadata(required any source, string filename) {}
	any function getBufferedImage(required any source) {}
	array function getAllBufferedImages(required any source) {}
	any function guessFormat(required any source) {}
	boolean function hasImageFileExtension(required any file) {}
	string function dumpImageFile(required any source) {}
	any function writeImageToBytes(required any src, required any format) {}
	void function writeImage(required any src, required any file, required any format) {}
}
