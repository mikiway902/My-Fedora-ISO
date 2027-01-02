package main

// These are checks on the two known Linux distributions, not licensing
// checks. Only compare components visible in the local RPM inventory.
const kompasStudy = "ascon-kompas-study-v25"
const polynomLibrary = "ascon-polynom-library-24.0"

func asconStatus(name string, versions map[string]string) (string, bool) {
	switch name {
	case kompasStudy:
		const dependency = "ascon-kompas-graphic-v25"
		if versions[dependency] == "" {
			return "Не найден " + dependency + ". Проверьте комплект АСКОН.", false
		}
		if versions[dependency] != versions[name] {
			return "Версии КОМПАС-3D и " + dependency + " различаются. Проверьте комплект АСКОН.", false
		}
		return "Версия графического компонента совпадает. Активацию лицензии проверьте в КОМПАС-3D.", true
	case polynomLibrary:
		const dependency = "ascon-commons-24.0"
		if versions[dependency] == "" {
			return "Не найден " + dependency + ". Проверьте комплект АСКОН.", false
		}
		return "Найден " + dependency + " " + versions[dependency] + ". Совместимость библиотеки с вашей редакцией КОМПАС-3D проверьте в программе.", true
	}
	return "", true
}
